package infinite

// blob.go — téléchargement d'un blob du CDN des films (fragments, temps forts), reprise sur les
// statuts du CDN et contrôle de la taille annoncée. Le CDN est public : aucun en-tête de jeton. Les octets rendus sont COMPRESSÉS ; la décompression est à
// l'appelant. La fonction sert aussi les images du stockage UGC (miniature, grande image d'une carte).

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	haloapi "github.com/JGtm/halo-api"
)

// drainBlobMax : ce qui est lu d'un corps non-200 avant fermeture (rendre la connexion au pool).
const drainBlobMax = 64 << 10

// retryableBlobStatus dit si un statut du CDN mérite une nouvelle tentative. Liste FERMÉE :
//   - 304 : artefact d'edge (aucun en-tête conditionnel n'est envoyé, le blob est vivant) ;
//   - 408/429/500/502/503/504 : transitoires côté serveur ou edge.
//
// Jamais retentés : 404/410 (blob absent, verdict définitif), 401/403 (sans objet sur un CDN
// public), tout autre 4xx.
func retryableBlobStatus(code int) bool {
	switch code {
	case http.StatusNotModified, http.StatusRequestTimeout, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// blobAttempt : l'issue d'UNE tentative de téléchargement de blob.
type blobAttempt struct {
	raw        []byte
	status     int // 0 si la requête n'a pas abouti, ou si le corps s'est coupé en route
	err        error
	retryAfter time.Duration
	// fatal : ne pas retenter (requête impossible à construire, ou erreur définitive du Doer).
	fatal bool
}

// DownloadBlob télécharge un blob du CDN et rend ses octets BRUTS (compressés) et le nombre d'essais
// qu'il a coûté (1 : obtenu du premier coup ; > 1 : grâce à une reprise, que l'appelant compte
// après avoir vérifié que les octets sont lisibles). Reprise : les essais
// et délais de la politique du client ([Retry.Essais], [Retry.DelaiBase], [Retry.Plafond],
// [Retry.HonoreRetryAfter]) sur les statuts de [retryableBlobStatus] et les échecs de transport ;
// jamais d'attente après le dernier essai ; une fin de contexte pendant l'attente rend `ctx.Err()`.
// Après un 304, les essais suivants envoient `Cache-Control: no-cache`.
//
// `tailleAnnoncee` (> 0) est la taille du blob brut annoncée par le manifeste : un blob d'une autre
// taille rend [*ErrChunkIncomplet], sans nouvelle tentative (un CDN qui sert un blob tronqué le
// resservirait). 0 : aucun contrôle.
func (c *Client) DownloadBlob(ctx context.Context, blobURL string, tailleAnnoncee int) (brut []byte, essais int, err error) {
	return c.DownloadBlobLimite(ctx, blobURL, tailleAnnoncee, 0)
}

// DownloadBlobLimite est [Client.DownloadBlob] avec un plafond de lecture : `tailleMax` (> 0) est le
// nombre maximal d'octets du corps ACCEPTÉ. Un `Content-Length` supérieur est refusé avant toute
// lecture ; sans lui, la lecture s'arrête à `tailleMax`+1 octets, jamais le corps entier en mémoire.
// Le dépassement rend [*BlobTropGrosError] (`errors.Is(err, ErrBlobTropGros)`), DÉFINITIF : aucune
// nouvelle tentative (un CDN qui sert un blob démesuré le resservirait). `tailleMax` <= 0 : aucun
// plafond, comportement de [Client.DownloadBlob].
func (c *Client) DownloadBlobLimite(ctx context.Context, blobURL string, tailleAnnoncee int, tailleMax int64) (brut []byte, essais int, err error) {
	if err := c.verifierGarde(ctx); err != nil {
		return nil, 0, err
	}
	start := time.Now()
	var lastStatus int
	var lastErr error
	revalider := false
	for n := 0; n < c.retry.Essais; n++ {
		at := c.fetchBlobOnce(ctx, blobURL, revalider, tailleMax)
		switch {
		case at.fatal:
			return nil, n + 1, at.err
		case at.err != nil:
			lastErr, lastStatus = at.err, 0
			slog.DebugContext(ctx, "halo_api: downloadBlob échec réseau (retry)", "url", blobURL, "attempt", n+1, "err", at.err)
		case at.status == http.StatusOK:
			raw, err := c.blobRecu(ctx, blobURL, at.raw, tailleAnnoncee, essaiBlob{n: n, revalider: revalider, start: start})
			return raw, n + 1, err
		case !retryableBlobStatus(at.status):
			slog.WarnContext(ctx, "halo_api: downloadBlob HTTP error", "url", blobURL, "status", at.status,
				"attempts", n+1, "duration_ms", time.Since(start).Milliseconds())
			return nil, n + 1, &BlobHTTPError{StatusCode: at.status, URL: blobURL, Attempts: n + 1}
		default:
			lastErr, lastStatus = nil, at.status
			revalider = revalider || at.status == http.StatusNotModified
			slog.DebugContext(ctx, "halo_api: downloadBlob HTTP error (retry)", "url", blobURL, "status", at.status,
				"attempt", n+1, "retry_after_s", at.retryAfter.Seconds())
		}
		if n < c.retry.Essais-1 {
			select {
			case <-ctx.Done():
			case <-time.After(c.retry.Delai(n, at.retryAfter)):
			}
			if ctx.Err() != nil {
				return nil, n + 1, ctx.Err()
			}
		}
	}
	return nil, c.retry.Essais, c.blobAbandon(ctx, blobURL, lastStatus, lastErr, start)
}

// fetchBlobOnce exécute UNE requête GET sur le CDN, sans jeton ; `revalider` pose
// `Cache-Control: no-cache` (seulement après un 304) ; `tailleMax` > 0 borne le corps lu.
func (c *Client) fetchBlobOnce(ctx context.Context, blobURL string, revalider bool, tailleMax int64) blobAttempt {
	if c.limiter != nil {
		_ = c.limiter.Wait(ctx) // une fin de contexte fait échouer la requête qui suit
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, blobURL, nil)
	if err != nil {
		return blobAttempt{err: fmt.Errorf("downloadBlob new request: %w", err), fatal: true}
	}
	if revalider {
		req.Header.Set("Cache-Control", "no-cache")
	}
	resp, err := c.doer.Do(req)
	if err != nil {
		return blobAttempt{err: err, fatal: estDefinitif(err)}
	}
	defer func() { _ = resp.Body.Close() }() // corps lu ou drainé ; la fermeture ne change pas l'issue
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, drainBlobMax)) // drainage best-effort
		return blobAttempt{status: resp.StatusCode, retryAfter: haloapi.ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())}
	}
	trop := blobAttempt{err: &BlobTropGrosError{URL: blobURL, Max: tailleMax}, fatal: true}
	if tailleMax > 0 && resp.ContentLength > tailleMax {
		return trop
	}
	raw, err := lireCorps(resp.Body, tailleMax)
	if tailleMax > 0 && int64(len(raw)) > tailleMax {
		return trop
	}
	if err != nil {
		return blobAttempt{err: fmt.Errorf("downloadBlob read: %w", err)}
	}
	return blobAttempt{raw: raw, status: resp.StatusCode}
}

// essaiBlob : l'essai qui a obtenu un 200 (rang à partir de 0, revalidation après un 304, début du
// téléchargement).
type essaiBlob struct {
	n         int
	revalider bool
	start     time.Time
}

// blobRecu traite un blob servi en 200 : contrôle de la taille annoncée (0 = inconnue), journal de
// succès.
func (c *Client) blobRecu(ctx context.Context, blobURL string, raw []byte, tailleAnnoncee int, e essaiBlob) ([]byte, error) {
	if tailleAnnoncee > 0 && len(raw) != tailleAnnoncee {
		appeler(c.crochets.BlobIncomplet)
		slog.WarnContext(ctx, "halo_api: blob de film d'une autre taille que celle annoncée — refusé",
			"url", blobURL, "annonce", tailleAnnoncee, "recu", len(raw), "attempts", e.n+1)
		return nil, &ErrChunkIncomplet{URL: blobURL, Annonce: tailleAnnoncee, Recu: len(raw)}
	}
	if e.n > 0 && e.revalider {
		slog.InfoContext(ctx, "halo_api: downloadBlob 304 puis succès", "url", blobURL, "attempts", e.n+1)
	}
	slog.DebugContext(ctx, "halo_api: downloadBlob succès", "url", blobURL, "bytes_compressed", len(raw),
		"attempts", e.n+1, "duration_ms", time.Since(e.start).Milliseconds())
	return raw, nil
}

// blobAbandon signale l'abandon après épuisement des essais et rend l'erreur définitive : typée
// ([*BlobHTTPError]) si le dernier essai portait un statut, sinon l'erreur de transport enveloppée.
func (c *Client) blobAbandon(ctx context.Context, blobURL string, status int, lastErr error, start time.Time) error {
	appeler(c.crochets.BlobEpuise)
	if status != 0 {
		slog.WarnContext(ctx, "halo_api: downloadBlob HTTP error", "url", blobURL, "status", status,
			"attempts", c.retry.Essais, "duration_ms", time.Since(start).Milliseconds())
		return &BlobHTTPError{StatusCode: status, URL: blobURL, Attempts: c.retry.Essais}
	}
	if c.crochets.JournalBlobReseau != nil {
		c.crochets.JournalBlobReseau(ctx, blobURL, c.retry.Essais, lastErr)
	} else {
		slog.WarnContext(ctx, "halo_api: downloadBlob échec réseau", "url", blobURL, "attempts", c.retry.Essais, "err", lastErr)
	}
	return fmt.Errorf("downloadBlob: %w", lastErr)
}

// appeler appelle un crochet non nil.
func appeler(f func()) {
	if f != nil {
		f()
	}
}

// lireCorps lit le corps d'un blob : en entier si `tailleMax` <= 0, sinon au plus `tailleMax`+1
// octets (le dernier suffit à l'appelant pour constater le dépassement).
func lireCorps(r io.Reader, tailleMax int64) ([]byte, error) {
	if tailleMax <= 0 {
		return io.ReadAll(r)
	}
	return io.ReadAll(io.LimitReader(r, tailleMax+1))
}

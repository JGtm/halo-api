package infinite

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// serveurCorpsLong sert `total` octets, par morceaux, et compte ceux qu'il a pu écrire avant que le
// client ne coupe la connexion. `annonce` pose Content-Length (sinon réponse découpée en morceaux).
func serveurCorpsLong(t *testing.T, total int, annonce bool) (*httptest.Server, *atomic.Int32, *atomic.Int64) {
	t.Helper()
	var requetes atomic.Int32
	var ecrits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requetes.Add(1)
		if annonce {
			w.Header().Set("Content-Length", strconv.Itoa(total))
		}
		morceau := []byte(strings.Repeat("x", 4096))
		for ecrit := 0; ecrit < total; {
			n := min(len(morceau), total-ecrit)
			m, err := w.Write(morceau[:n])
			ecrits.Add(int64(m))
			if err != nil {
				return
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			ecrit += n
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &requetes, &ecrits
}

// TestDownloadBlobLimite_Depassement : un corps plus gros que le plafond (annoncé ou non) rend
// [ErrBlobTropGros], sans nouvelle tentative, et la lecture s'arrête près du plafond.
func TestDownloadBlobLimite_Depassement(t *testing.T) {
	const plafond, total = 10 << 10, 50 << 20
	for _, annonce := range []bool{false, true} {
		srv, requetes, _ := serveurCorpsLong(t, total, annonce)
		c := New(srv.Client(), sansDelai(RetryHaloClient()))
		b, essais, err := c.DownloadBlobLimite(context.Background(), srv.URL, 0, plafond)
		var tg *BlobTropGrosError
		if !errors.Is(err, ErrBlobTropGros) || !errors.As(err, &tg) || tg.Max != plafond {
			t.Fatalf("annonce=%v : err = %v", annonce, err)
		}
		if b != nil || essais != 1 || requetes.Load() != 1 {
			t.Errorf("annonce=%v : octets=%d essais=%d requêtes=%d", annonce, len(b), essais, requetes.Load())
		}
		if IsNotFound(err) || IsAuthError(err) {
			t.Errorf("annonce=%v : le dépassement ne doit être ni absence ni refus d'auth", annonce)
		}
	}
}

// TestDownloadBlobLimite_LectureBornee : sans Content-Length, le serveur ne peut pas écrire les
// 50 Mo : la lecture est coupée près du plafond.
func TestDownloadBlobLimite_LectureBornee(t *testing.T) {
	const plafond, total = 10 << 10, 50 << 20
	srv, _, ecrits := serveurCorpsLong(t, total, false)
	c := New(srv.Client(), sansDelai(RetryHaloClient()))
	if _, _, err := c.DownloadBlobLimite(context.Background(), srv.URL, 0, plafond); !errors.Is(err, ErrBlobTropGros) {
		t.Fatalf("err = %v", err)
	}
	if got := ecrits.Load(); got >= total/2 {
		t.Errorf("le serveur a écrit %d octets sur %d : le corps n'a pas été borné", got, total)
	}
}

// TestDownloadBlobLimite_SousLePlafondEtSansPlafond : un corps qui tient (taille exacte du plafond
// comprise), un plafond 0 et la méthode sans plafond rendent les mêmes octets.
func TestDownloadBlobLimite_SousLePlafondEtSansPlafond(t *testing.T) {
	srv, _, _ := serveurCorpsLong(t, 8192, false)
	c := New(srv.Client(), sansDelai(RetryHaloClient()))
	for _, max := range []int64{8192, 1 << 20, 0, -1} {
		b, essais, err := c.DownloadBlobLimite(context.Background(), srv.URL, 8192, max)
		if err != nil || len(b) != 8192 || essais != 1 {
			t.Errorf("plafond %d : octets=%d essais=%d err=%v", max, len(b), essais, err)
		}
	}
	b, _, err := c.DownloadBlob(context.Background(), srv.URL, 0)
	if err != nil || len(b) != 8192 {
		t.Errorf("DownloadBlob : octets=%d err=%v", len(b), err)
	}
	if _, _, err := c.DownloadBlobLimite(context.Background(), srv.URL, 0, 8191); !errors.Is(err, ErrBlobTropGros) {
		t.Errorf("un octet de trop : err = %v", err)
	}
}

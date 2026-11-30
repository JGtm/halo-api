package infinite

// lectures_brutes_test.go — les lectures brutes (octets tels que le service les rend) des
// statistiques d'un match et de la personnalisation d'un joueur : mêmes adresses, mêmes en-têtes,
// mêmes erreurs et même politique de reprise que les lectures typées, et aucun décodage.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	haloapi "github.com/JGtm/halo-api"
	"github.com/JGtm/halo-api/haloapitest"
)

// corpsNonCanonique : un JSON qu'un décodage suivi d'un réencodage ne rendrait pas à l'identique
// (ordre des clés, espaces, entier hors de la plage exacte d'un flottant, échappement, accents).
const corpsNonCanonique = "{ \"Z\" : 1,\n  \"A\" :  12345678901234567890, \"Nom\":\"caf\u00e9 \\u0041\" }\n"

// enteteAttendu : les en-têtes que pose un appel de jetons Spartan et Clearance (noms canoniques,
// triés par l'enregistreur).
const enteteAttendu = " [343-Clearance=cl; Accept=application/json; X-343-Authorization-Spartan=sp]"

func TestGetMatchStatsRaw_OctetsURLEtEntetes(t *testing.T) {
	client, e := clientEnregistreur(http.StatusOK, corpsNonCanonique)
	got, err := client.GetMatchStatsRaw(context.Background(), authTest, matchTest)
	if err != nil || string(got) != corpsNonCanonique {
		t.Fatalf("octets %q, erreur %v, attendu le corps du service à l'identique", got, err)
	}
	const attendu = "GET https://halostats.svc.halowaypoint.com:443/hi/matches/" + matchTest + "/stats" + enteteAttendu
	if reqs := e.Requetes(); len(reqs) != 1 || reqs[0] != attendu {
		t.Errorf("requêtes = %q\nattendu    %q", reqs, attendu)
	}
}

// TestGetMatchStatsRaw_NeDecodePas : la lecture brute rend un corps qui n'est pas du JSON, là où la
// lecture typée échoue au décodage.
func TestGetMatchStatsRaw_NeDecodePas(t *testing.T) {
	client, _ := clientEnregistreur(http.StatusOK, "pas du json")
	if got, err := client.GetMatchStatsRaw(context.Background(), authTest, matchTest); err != nil || string(got) != "pas du json" {
		t.Errorf("octets %q, erreur %v", got, err)
	}
	if _, err := client.GetMatchStats(context.Background(), authTest, matchTest); err == nil {
		t.Error("GetMatchStats : erreur de décodage attendue")
	}
}

func TestGetMatchStatsRaw_RefuseUnIdentifiantQuiNEstPasUnUUID(t *testing.T) {
	for _, id := range []string{"", "abc", "../x", matchTest + "/../y", matchTest + "?a=b"} {
		client, e := clientEnregistreur(http.StatusOK, "{}")
		if _, err := client.GetMatchStatsRaw(context.Background(), authTest, id); err == nil {
			t.Errorf("%q : erreur attendue", id)
		}
		if n := len(e.Requetes()); n != 0 {
			t.Errorf("%q : %d requête(s) envoyée(s), attendu 0", id, n)
		}
	}
}

func TestGetMatchStatsRaw_AdresseInjectee(t *testing.T) {
	client, e := clientEnregistreur(http.StatusOK, "{}")
	client = client.WithEndpoints(DefaultEndpoints().Avec(CleStats, "https://stats.test/").AvecPrefixeJeu("h5"))
	if _, err := client.GetMatchStatsRaw(context.Background(), authTest, matchTest); err != nil {
		t.Fatal(err)
	}
	const attendu = "GET https://stats.test/h5/matches/" + matchTest + "/stats" + enteteAttendu
	if reqs := e.Requetes(); len(reqs) != 1 || reqs[0] != attendu {
		t.Errorf("requêtes = %q\nattendu    %q", reqs, attendu)
	}
}

// TestLecturesBrutes_StatutTypeEtReprise : un non-200 est une [*HTTPError] (comme les lectures
// typées) ; un 5xx est retenté selon la politique du client, un 404 ne l'est pas.
func TestLecturesBrutes_StatutTypeEtReprise(t *testing.T) {
	appels := map[string]func(c *Client) ([]byte, error){
		"GetMatchStatsRaw": func(c *Client) ([]byte, error) {
			return c.GetMatchStatsRaw(context.Background(), authTest, matchTest)
		},
		"GetCustomizationPublicRaw": func(c *Client) ([]byte, error) {
			return c.GetCustomizationPublicRaw(context.Background(), authTest, "5")
		},
	}
	for nom, appel := range appels {
		t.Run(nom, func(t *testing.T) {
			var n atomic.Int32
			e := &haloapitest.Enregistreur{Repondre: func(int, *http.Request) *http.Response {
				if n.Add(1) < 3 {
					return haloapitest.Reponse(http.StatusInternalServerError, "")
				}
				return haloapitest.Reponse(http.StatusOK, corpsNonCanonique)
			}}
			got, err := appel(New(&http.Client{Transport: e}, sansDelai(RetryHaloClient())))
			if err != nil || string(got) != corpsNonCanonique || len(e.Requetes()) != 3 {
				t.Errorf("octets %q, erreur %v, %d requête(s), attendu le corps après trois essais", got, err, len(e.Requetes()))
			}

			absent, ea := clientEnregistreur(http.StatusNotFound, "absent")
			_, err = appel(absent)
			var he *HTTPError
			if !errors.As(err, &he) || he.StatusCode != http.StatusNotFound || !IsNotFound(err) || len(ea.Requetes()) != 1 {
				t.Errorf("404 : erreur %v, %d requête(s), attendu une *HTTPError 404 sans reprise", err, len(ea.Requetes()))
			}
			refuse, _ := clientEnregistreur(http.StatusForbidden, "")
			if _, err = appel(refuse); !errors.As(err, &he) || he.StatusCode != http.StatusForbidden || !IsAuthError(err) {
				t.Errorf("403 : erreur %v, attendu une *HTTPError 403 d'authentification", err)
			}
		})
	}
}

// TestLecturesBrutes_GardeDAbord : une garde du Doer qui refuse arrête l'appel avant toute émission.
func TestLecturesBrutes_GardeDAbord(t *testing.T) {
	cause := errors.New("sortie refusée")
	for nom, appel := range map[string]func(c *Client) error{
		"GetMatchStatsRaw": func(c *Client) error {
			_, err := c.GetMatchStatsRaw(context.Background(), authTest, matchTest)
			return err
		},
		"GetCustomizationPublicRaw": func(c *Client) error {
			_, err := c.GetCustomizationPublicRaw(context.Background(), authTest, "5")
			return err
		},
	} {
		d := &doerGarde{refus: haloapi.NonRetryable(cause)}
		err := appel(New(d, sansDelai(RetryHaloClient())))
		if !errors.Is(err, cause) || !errors.Is(err, haloapi.ErrDefinitif) || d.n.Load() != 0 || d.verifs.Load() != 1 {
			t.Errorf("%s : erreur %v, émissions=%d gardes=%d, attendu la cause définitive, 0 émission, 1 garde",
				nom, err, d.n.Load(), d.verifs.Load())
		}
	}
}

func TestGetCustomizationPublicRaw_OctetsURLEtEntetes(t *testing.T) {
	client, e := clientEnregistreur(http.StatusOK, corpsNonCanonique)
	got, err := client.GetCustomizationPublicRaw(context.Background(), authTest, "2535400000000000")
	if err != nil || string(got) != corpsNonCanonique {
		t.Fatalf("octets %q, erreur %v, attendu le corps du service à l'identique", got, err)
	}
	const attendu = "GET https://economy.svc.halowaypoint.com/hi/players/xuid(2535400000000000)/customization?view=public" + enteteAttendu
	if reqs := e.Requetes(); len(reqs) != 1 || reqs[0] != attendu {
		t.Errorf("requêtes = %q\nattendu    %q", reqs, attendu)
	}
}

// TestGetCustomizationPublicRaw_MemeLectureQueLaVuePublique : la lecture brute vise la même adresse
// que [Client.GetCustomizationPublic], et son corps décodé donne le même bloc d'apparence.
func TestGetCustomizationPublicRaw_MemeLectureQueLaVuePublique(t *testing.T) {
	const corps = `{"Appearance":{"ServiceTag":"ABC1"},"ArmorCores":{"ArmorCores":[]}}`
	typee, et := clientEnregistreur(http.StatusOK, corps)
	brute, eb := clientEnregistreur(http.StatusOK, corps)
	dto, err := typee.GetCustomizationPublic(context.Background(), authTest, "5")
	if err != nil || dto.ServiceTag != "ABC1" {
		t.Fatalf("GetCustomizationPublic = %+v, %v", dto, err)
	}
	octets, err := brute.GetCustomizationPublicRaw(context.Background(), authTest, "5")
	if err != nil || string(octets) != corps {
		t.Fatalf("GetCustomizationPublicRaw = %q, %v", octets, err)
	}
	if a, b := et.Requetes(), eb.Requetes(); len(a) != 1 || len(b) != 1 || a[0] != b[0] {
		t.Errorf("requêtes typée %q, brute %q, attendu la même", a, b)
	}
	if redecode, err := DecodeCustomizationAppearance(octets); err != nil || *redecode != *dto {
		t.Errorf("décodage des octets bruts = %+v, %v, attendu %+v", redecode, err, dto)
	}
}

func TestGetCustomizationPublicRaw_XuidVideOuIllisible(t *testing.T) {
	for _, xuid := range []string{"", " "} {
		client, e := clientEnregistreur(http.StatusOK, "{}")
		if _, err := client.GetCustomizationPublicRaw(context.Background(), authTest, xuid); err == nil {
			t.Errorf("%q : erreur attendue", xuid)
		}
		if n := len(e.Requetes()); n != 0 {
			t.Errorf("%q : %d requête(s) envoyée(s), attendu 0", xuid, n)
		}
	}
	// Un xuid à caractères réservés reste dans son segment (échappé), comme la lecture typée.
	client, e := clientEnregistreur(http.StatusOK, "{}")
	if _, err := client.GetCustomizationPublicRaw(context.Background(), authTest, "1/2"); err != nil {
		t.Fatal(err)
	}
	if reqs := e.Requetes(); len(reqs) != 1 || !strings.HasPrefix(reqs[0], "GET https://economy.svc.halowaypoint.com/hi/players/xuid(1%2F2)/customization?view=public") {
		t.Errorf("requêtes = %q", reqs)
	}
}

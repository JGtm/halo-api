package infinite

import "testing"

func TestBuildAssetImageURL(t *testing.T) {
	const pfx = "https://blobs-infiniteugc.svc.halowaypoint.com/ugcstorage/map/A/B"

	cases := []struct {
		name   string
		prefix string
		paths  []string
		want   string
	}{
		{
			name:   "thumbnail prioritaire",
			prefix: pfx + "/",
			paths:  []string{"map.mvar", "images/hero.jpg", "images/thumbnail.jpg"},
			want:   pfx + "/images/thumbnail.jpg",
		},
		{
			name:   "ajoute le slash manquant au prefix",
			prefix: pfx, // sans slash final
			paths:  []string{"images/thumbnail.png"},
			want:   pfx + "/images/thumbnail.png",
		},
		{
			name:   "hero/screenshot si pas de thumbnail",
			prefix: pfx + "/",
			paths:  []string{"data.bin", "images/screenshot1.jpg"},
			want:   pfx + "/images/screenshot1.jpg",
		},
		{
			name:   "1re image si ni thumbnail ni hero",
			prefix: pfx + "/",
			paths:  []string{"map.mvar", "images/cover.webp", "images/other.png"},
			want:   pfx + "/images/cover.webp",
		},
		{
			name:   "aucune image → vide",
			prefix: pfx + "/",
			paths:  []string{"map.mvar", "config.json"},
			want:   "",
		},
		{name: "prefix vide → vide", prefix: "", paths: []string{"images/thumbnail.jpg"}, want: ""},
		{name: "pas de paths → vide", prefix: pfx, paths: nil, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := BuildAssetImageURL(tc.prefix, tc.paths); got != tc.want {
				t.Errorf("BuildAssetImageURL(%q, %v) = %q, want %q", tc.prefix, tc.paths, got, tc.want)
			}
		})
	}
}

// TestBuildAssetHeroURL : grande image de présentation (hero, à défaut screenshot), jamais la
// miniature. Les cinq premières lignes reprennent la forme des listes de fichiers publiées par
// Discovery UGC pour cinq cartes (fichier de carte, hero, captures, miniature).
func TestBuildAssetHeroURL(t *testing.T) {
	const pfx = "https://blobs-infiniteugc.svc.halowaypoint.com/ugcstorage/map/A/B"

	cases := []struct {
		name   string
		prefix string
		paths  []string
		want   string
	}{
		// Listes réelles relevées le 2026-11-29 sur la page publique de chaque carte.
		{"Streets", pfx + "/", []string{"images/hero.png", "images/thumbnail.png", "sgh_streets.mvar"}, pfx + "/images/hero.png"},
		{"Bazaar", pfx + "/", []string{"ctf_bazaar.mvar", "images/hero.png", "images/thumbnail.png"}, pfx + "/images/hero.png"},
		{"Live Fire", pfx + "/", []string{"images/hero.jpg", "images/screenshot1.jpg", "images/thumbnail.jpg", "map.mvar", "sgh_interlock.mvar"}, pfx + "/images/hero.jpg"},
		{"Recharge", pfx + "/", []string{"images/hero.jpg", "images/screenshot1.jpg", "images/thumbnail.png", "sgh_blueprint.mvar"}, pfx + "/images/hero.jpg"},
		{"Aquarius", pfx + "/", []string{"ctf_aquarius.mvar", "images/hero.png", "images/screenshot1.jpg", "images/thumbnail.png"}, pfx + "/images/hero.png"},
		{"sans hero, screenshot le plus petit", pfx + "/", []string{"map.mvar", "images/screenshot2.jpg", "images/screenshot1.jpg", "images/thumbnail.jpg"}, pfx + "/images/screenshot1.jpg"},
		{"hero prime sur screenshot", pfx + "/", []string{"images/screenshot1.jpg", "images/hero.jpg"}, pfx + "/images/hero.jpg"},
		{"miniature seule", pfx + "/", []string{"map.mvar", "images/thumbnail.jpg"}, ""},
		{"autre image seule", pfx + "/", []string{"images/cover.webp"}, ""},
		{"majuscules retenues", pfx + "/", []string{"images/HERO.PNG"}, pfx + "/images/HERO.PNG"},
		{"hero non image ignoré", pfx + "/", []string{"hero.mvar", "images/screenshot1.png"}, pfx + "/images/screenshot1.png"},
		{"espaces rognés", pfx + "/", []string{"  images/hero.webp "}, pfx + "/images/hero.webp"},
		{"prefix sans barre", pfx, []string{"images/hero.jpeg"}, pfx + "/images/hero.jpeg"},
		{"prefix vide", "", []string{"images/hero.jpg"}, ""},
		{"liste vide", pfx, nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := BuildAssetHeroURL(tc.prefix, tc.paths); got != tc.want {
				t.Errorf("BuildAssetHeroURL(%q, %v) = %q, want %q", tc.prefix, tc.paths, got, tc.want)
			}
		})
	}
}

// TestBuildAssetImageURLSurListesAvecHero : témoin de non-régression, la miniature reste
// prioritaire quand la liste porte aussi une grande image.
func TestBuildAssetImageURLSurListesAvecHero(t *testing.T) {
	const pfx = "https://blobs.example/x"
	paths := []string{"map.mvar", "images/hero.png", "images/screenshot1.png", "images/thumbnail.png"}
	if got, want := BuildAssetImageURL(pfx, paths), pfx+"/images/thumbnail.png"; got != want {
		t.Errorf("BuildAssetImageURL = %q, want %q", got, want)
	}
}

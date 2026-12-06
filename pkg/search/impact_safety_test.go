package search

import (
	"slices"
	"testing"
)

func TestImpact_NilEngineAndPolyglotLangFilters(t *testing.T) {
	t.Run("nil Engine fails closed", func(t *testing.T) {
		var nilEng *Engine
		if _, err := nilEng.FindImpact(ImpactOptions{Symbol: "Foo"}); err == nil {
			t.Fatal("expected error for nil Engine")
		}
	})

	t.Run("extensionsForImpactLang supports shell, ruby, csharp, and php", func(t *testing.T) {
		cases := []struct {
			lang string
			want []string
		}{
			{"shell", []string{".sh", ".bash", ".zsh"}},
			{"bash", []string{".sh", ".bash", ".zsh"}},
			{"ruby", []string{".rb"}},
			{"rb", []string{".rb"}},
			{"csharp", []string{".cs"}},
			{"c#", []string{".cs"}},
			{"php", []string{".php"}},
		}
		for _, tc := range cases {
			got, err := extensionsForImpactLang(tc.lang)
			if err != nil {
				t.Fatalf("extensionsForImpactLang(%q) failed: %v", tc.lang, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("extensionsForImpactLang(%q) = %v, want %v", tc.lang, got, tc.want)
			}
		}
	})
}

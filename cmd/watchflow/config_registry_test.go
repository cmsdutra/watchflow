package main

import (
	"sort"
	"strings"
	"testing"

	"github.com/watchflow/watchflow/internal/config"
	"github.com/watchflow/watchflow/internal/providers"
)

// typedDefault converte o padrão textual de um parâmetro no tipo que o YAML
// produziria, para passar pelo Validate do provider.
func typedDefault(f *config.Field) interface{} {
	switch f.Kind {
	case config.KindBool:
		return f.Default == "true"
	case config.KindStringList:
		return []interface{}{}
	}
	return f.Default
}

// TestActionRegistryMatchesProviders confere que o catálogo de ações da tela
// de Configuração descreve exatamente as ações e os parâmetros que os
// providers ligados ao binário aceitam.
func TestActionRegistryMatchesProviders(t *testing.T) {
	registered := providers.DefaultRegistry.List()
	var described []string
	for _, a := range config.Actions {
		described = append(described, a.Name)
	}
	sort.Strings(described)
	if strings.Join(registered, ",") != strings.Join(described, ",") {
		t.Fatalf("ações divergem:\n providers: %v\n catálogo:  %v", registered, described)
	}

	for _, spec := range config.Actions {
		action, _ := providers.DefaultRegistry.Get(spec.Name)
		lister, ok := action.(providers.ParamLister)
		if !ok {
			t.Errorf("%s: provider não implementa ParamLister", spec.Name)
			continue
		}

		want := append([]string(nil), lister.ParamNames()...)
		var got []string
		for _, p := range spec.Params {
			got = append(got, p.Key)
		}
		sort.Strings(want)
		sort.Strings(got)
		if strings.Join(want, ",") != strings.Join(got, ",") {
			t.Errorf("%s: parâmetros divergem:\n provider: %v\n catálogo: %v", spec.Name, want, got)
		}

		// Cada padrão declarado precisa ser aceito pelo provider.
		for i := range spec.Params {
			p := &spec.Params[i]
			if p.Label == "" || p.Help == "" {
				t.Errorf("%s.%s: sem rótulo ou ajuda", spec.Name, p.Key)
			}
			if p.Default == "" {
				continue
			}
			params := map[string]interface{}{p.Key: typedDefault(p)}
			if req := spec.Param("target"); req != nil && p.Key != "target" {
				params["target"] = "/tmp/x"
			}
			if err := action.Validate(params); err != nil {
				t.Errorf("%s.%s: padrão %q recusado pelo provider: %v", spec.Name, p.Key, p.Default, err)
			}
		}
	}
}

func TestLookupAction(t *testing.T) {
	if config.LookupAction("git.push") == nil {
		t.Fatal("git.push não encontrado")
	}
	if config.LookupAction("nao.existe") != nil {
		t.Fatal("ação inexistente encontrada")
	}
}

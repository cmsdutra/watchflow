package config

import (
	"reflect"
	"strings"
	"testing"
)

// yamlKeys devolve as chaves yaml declaradas nos campos de t.
func yamlKeys(t reflect.Type) []string {
	var keys []string
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("yaml")
		name := strings.Split(tag, ",")[0]
		if name == "" || name == "-" {
			continue
		}
		keys = append(keys, name)
	}
	return keys
}

// TestFieldRegistryCoversSchema garante que toda opção do schema aparece na
// tela de Configuração: uma chave nova em Config sem registro em fields.go
// reprova aqui.
func TestFieldRegistryCoversSchema(t *testing.T) {
	cases := []struct {
		prefix  string
		typ     reflect.Type
		section *Section
	}{
		{"", reflect.TypeOf(Config{}), nil},
		{"daemon", reflect.TypeOf(DaemonConfig{}), &DaemonSection},
		{"notifications", reflect.TypeOf(NotificationConfig{}), &NotificationsSection},
		{"watchers", reflect.TypeOf(WatcherConfig{}), &WatcherSection},
		{"pipelines", reflect.TypeOf(Pipeline{}), &PipelineSection},
		{"pipelines.steps", reflect.TypeOf(Step{}), nil},
	}

	for _, c := range cases {
		for _, key := range yamlKeys(c.typ) {
			full := key
			if c.prefix != "" {
				full = c.prefix + "." + key
			}
			if structuralKeys[full] || structuralKeys[key] && c.prefix == "" {
				continue
			}
			// Os campos de um passo (action, params) são editados a partir
			// do catálogo de ações, não do registro de campos.
			if c.prefix == "pipelines.steps" {
				continue
			}
			if c.section == nil || c.section.Field(key) == nil {
				t.Errorf("opção '%s' do schema não está registrada em fields.go", full)
			}
		}
	}
}

// TestFieldRegistryHasNoStaleEntries garante o caminho inverso: nenhum campo
// registrado aponta para uma chave que o schema não tem.
func TestFieldRegistryHasNoStaleEntries(t *testing.T) {
	types := map[*Section]reflect.Type{
		&DaemonSection:        reflect.TypeOf(DaemonConfig{}),
		&NotificationsSection: reflect.TypeOf(NotificationConfig{}),
		&WatcherSection:       reflect.TypeOf(WatcherConfig{}),
		&PipelineSection:      reflect.TypeOf(Pipeline{}),
	}
	for sec, typ := range types {
		known := map[string]bool{}
		for _, k := range yamlKeys(typ) {
			known[k] = true
		}
		for _, f := range sec.Fields {
			if !known[f.Key] {
				t.Errorf("seção '%s': campo '%s' registrado mas inexistente no schema", sec.Key, f.Key)
			}
			if f.Label == "" || f.Help == "" {
				t.Errorf("seção '%s': campo '%s' sem rótulo ou ajuda", sec.Key, f.Key)
			}
			if f.Kind == KindChoice && len(f.Choices) == 0 {
				t.Errorf("seção '%s': campo '%s' é escolha mas não tem opções", sec.Key, f.Key)
			}
			if f.Default != "" && f.Kind != KindPipelineRefs {
				if err := f.Validate(f.Default); err != nil {
					t.Errorf("seção '%s': padrão de '%s' não passa na própria validação: %v", sec.Key, f.Key, err)
				}
			}
		}
	}
}

func TestFieldValidate(t *testing.T) {
	pull := WatcherSection.Field("pull_interval")
	debounce := WatcherSection.Field("debounce")
	level := DaemonSection.Field("log_level")
	workers := DaemonSection.Field("max_concurrent_pipelines")
	name := WatcherSection.Field("name")

	cases := []struct {
		f     *Field
		value string
		ok    bool
	}{
		{pull, "0", true},
		{pull, "1m", true},
		{pull, "10s", false},
		{pull, "-1m", false},
		{pull, "abc", false},
		{debounce, "0s", false},
		{debounce, "15s", true},
		{level, "debug", true},
		{level, "trace", false},
		{workers, "0", false},
		{workers, "4", true},
		{workers, "x", false},
		{name, "", false},
		{name, "chaos", true},
	}
	for _, c := range cases {
		err := c.f.Validate(c.value)
		if (err == nil) != c.ok {
			t.Errorf("%s=%q: erro=%v, esperava ok=%v", c.f.Key, c.value, err, c.ok)
		}
	}
}

func TestValidateGlob(t *testing.T) {
	for _, ok := range []string{"**/*.md", ".git/**", "*.{md,base}", `dir\sub\*.md`} {
		if err := ValidateGlob(ok); err != nil {
			t.Errorf("%q deveria ser válido: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "  ", "[abc", "{a,b"} {
		if err := ValidateGlob(bad); err == nil {
			t.Errorf("%q deveria ser inválido", bad)
		}
	}
	ignore := WatcherSection.Field("ignore")
	if err := ignore.ValidateItem("[x"); err == nil {
		t.Error("ValidateItem deveria validar o glob")
	}
}

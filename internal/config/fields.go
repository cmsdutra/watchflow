package config

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gobwas/glob"
)

// Registro de campos do schema: o que a tela de Configuração mostra para cada
// opção do config.yaml (rótulo, tipo de edição, padrão, ajuda e validação
// imediata). A validação completa continua sendo LoadBytes; aqui só ficam as
// checagens de um campo isolado, para dar retorno enquanto o usuário digita.
//
// Toda opção nova do schema precisa ser registrada aqui: TestFieldRegistry
// percorre as structs de Config e falha se alguma tag yaml ficar de fora.

// FieldKind é o tipo de edição de um campo.
type FieldKind int

const (
	// KindText é uma caixa de texto livre.
	KindText FieldKind = iota
	// KindDuration é texto validado por time.ParseDuration.
	KindDuration
	// KindBool alterna entre true e false.
	KindBool
	// KindChoice percorre uma lista fechada de opções.
	KindChoice
	// KindInt é um inteiro.
	KindInt
	// KindStringList é uma lista de textos (globs, salvo campo com NotGlob).
	KindStringList
	// KindPipelineRefs é uma lista de nomes de pipelines existentes.
	KindPipelineRefs
)

// String devolve o nome do tipo, usado em mensagens e testes.
func (k FieldKind) String() string {
	switch k {
	case KindText:
		return "texto"
	case KindDuration:
		return "duração"
	case KindBool:
		return "booleano"
	case KindChoice:
		return "escolha"
	case KindInt:
		return "inteiro"
	case KindStringList:
		return "lista"
	case KindPipelineRefs:
		return "pipelines"
	}
	return "desconhecido"
}

// ScalarKind devolve como o valor do campo é gravado no YAML. Só faz sentido
// para tipos escalares.
func (k FieldKind) ScalarKind() ScalarKind {
	switch k {
	case KindBool:
		return ScalarBool
	case KindInt:
		return ScalarInt
	}
	return ScalarString
}

// Field descreve uma opção do config.yaml.
type Field struct {
	// Key é a chave no YAML.
	Key string
	// Label é o rótulo curto exibido no formulário.
	Label string
	Kind  FieldKind
	// Default é o valor efetivo quando a chave é omitida ("" = sem padrão).
	Default string
	// Choices lista as opções de um KindChoice.
	Choices []string
	// Required indica que o campo não pode ficar vazio.
	Required bool
	// Help é o texto de ajuda exibido abaixo do formulário.
	Help string
	// NotGlob indica lista que não é de globs (ex.: argumentos de um comando).
	NotGlob bool
	// Check valida um valor escalar isolado. Opcional.
	Check func(value string) error
}

// Validate aplica as checagens do campo a um valor escalar.
func (f *Field) Validate(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		if f.Required {
			return fmt.Errorf("%s é obrigatório", f.Key)
		}
		return nil
	}
	switch f.Kind {
	case KindDuration:
		if _, err := time.ParseDuration(value); err != nil {
			return fmt.Errorf("%s: duração inválida '%s' (ex.: 30s, 5m, 1h)", f.Key, value)
		}
	case KindBool:
		if value != "true" && value != "false" {
			return fmt.Errorf("%s: use true ou false", f.Key)
		}
	case KindInt:
		if _, err := strconv.Atoi(value); err != nil {
			return fmt.Errorf("%s: '%s' não é um número inteiro", f.Key, value)
		}
	case KindChoice:
		valid := false
		for _, c := range f.Choices {
			if c == value {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("%s: '%s' inválido; use: %s", f.Key, value, strings.Join(f.Choices, ", "))
		}
	}
	if f.Check != nil {
		return f.Check(value)
	}
	return nil
}

// ValidateItem valida um item de um campo do tipo lista. Nas listas do schema
// (ignore, include, exclude) todo item é um padrão glob.
func (f *Field) ValidateItem(item string) error {
	if f.Kind != KindStringList || f.NotGlob {
		return nil
	}
	return ValidateGlob(item)
}

// ValidateGlob confere um padrão glob com a mesma biblioteca e o mesmo
// separador usados pelo filtro de eventos e pelo mirror.sync.
func ValidateGlob(pattern string) error {
	norm := strings.TrimSpace(filepath.ToSlash(pattern))
	if norm == "" {
		return fmt.Errorf("padrão vazio")
	}
	if _, err := glob.Compile(norm, '/'); err != nil {
		return fmt.Errorf("padrão glob inválido '%s': %w", norm, err)
	}
	return nil
}

// Section agrupa os campos de uma parte do schema.
type Section struct {
	// Key é a chave da seção no YAML ("" para o topo do documento).
	Key    string
	Title  string
	Fields []Field
}

// Field devolve o campo de chave key, ou nil.
func (s *Section) Field(key string) *Field {
	for i := range s.Fields {
		if s.Fields[i].Key == key {
			return &s.Fields[i]
		}
	}
	return nil
}

func positiveInt(key string) func(string) error {
	return func(v string) error {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return fmt.Errorf("%s deve ser maior que 0", key)
		}
		return nil
	}
}

func nonNegativeInt(key string) func(string) error {
	return func(v string) error {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("%s não pode ser negativo", key)
		}
		return nil
	}
}

func positiveDuration(key string) func(string) error {
	return func(v string) error {
		d, err := time.ParseDuration(v)
		if err == nil && d <= 0 {
			return fmt.Errorf("%s deve ser maior que zero", key)
		}
		return nil
	}
}

func checkPullInterval(v string) error {
	d, err := time.ParseDuration(v)
	if err != nil {
		return nil // o tipo duração já reporta
	}
	if d < 0 {
		return fmt.Errorf("pull_interval não pode ser negativo")
	}
	if d > 0 && d < MinPullInterval {
		return fmt.Errorf("pull_interval de %s é curto demais; use no mínimo %s ou 0 para desativar", v, MinPullInterval)
	}
	return nil
}

// orderedChoices devolve as opções válidas de m numa ordem estável e legível.
func orderedChoices(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for _, k := range []string{"debug", "info", "warn", "error", "desktop", "log", "webhook"} {
		if m[k] {
			out = append(out, k)
		}
	}
	return out
}

// DaemonSection descreve a seção 'daemon'.
var DaemonSection = Section{
	Key:   "daemon",
	Title: "Daemon",
	Fields: []Field{
		{
			Key: "state_dir", Label: "Diretório de estado", Kind: KindText,
			Default: "~/.local/state/watchflow",
			Help:    "Onde ficam o banco SQLite (state.db) e os logs. Só vale após reiniciar o serviço.",
		},
		{
			Key: "socket_path", Label: "Socket", Kind: KindText,
			Default: "/run/user/${UID}/watchflow.sock",
			Help: "Socket de controle usado pela CLI e pela TUI. ${UID} é expandido para o usuário atual; " +
				"no Windows o padrão fica dentro do diretório de estado. Só vale após reiniciar o serviço.",
		},
		{
			Key: "log_level", Label: "Nível de log", Kind: KindChoice,
			Default: "info", Choices: orderedChoices(validLogLevels),
			Help: "Detalhamento dos logs estruturados.",
		},
		{
			Key: "max_concurrent_pipelines", Label: "Pipelines em paralelo", Kind: KindInt,
			Default: "2", Check: positiveInt("max_concurrent_pipelines"),
			Help: "Quantos pipelines rodam ao mesmo tempo, sempre em repositórios distintos.",
		},
	},
}

// NotificationsSection descreve a seção 'notifications'.
var NotificationsSection = Section{
	Key:   "notifications",
	Title: "Notificações",
	Fields: []Field{
		{Key: "enabled", Label: "Ativas", Kind: KindBool, Default: "false", Help: "Liga ou desliga todos os alertas."},
		{Key: "on_success", Label: "Em sucesso", Kind: KindBool, Default: "false", Help: "Avisa a cada sincronização concluída. Costuma ser ruidoso."},
		{Key: "on_error", Label: "Em erro", Kind: KindBool, Default: "false", Help: "Avisa em falhas de rede ou de passo."},
		{Key: "on_conflict", Label: "Em conflito", Kind: KindBool, Default: "false", Help: "Avisa quando um merge é abortado por conflito e o watcher para."},
		{
			Key: "backend", Label: "Canal", Kind: KindChoice,
			Default: "desktop", Choices: orderedChoices(validNotificationBackends),
			Help: "desktop: notificação do sistema; log: só registra no log; webhook: POST JSON para webhook_url.",
		},
		{
			Key: "webhook_url", Label: "URL do webhook", Kind: KindText,
			Help: "Obrigatória quando o canal é webhook. Recebe {kind, watcher, title, message, detail, timestamp}.",
		},
	},
}

// WatcherSection descreve cada item da lista 'watchers'.
var WatcherSection = Section{
	Key:   "watchers",
	Title: "Watchers",
	Fields: []Field{
		{Key: "name", Label: "Nome", Kind: KindText, Required: true, Help: "Identificador único do watcher."},
		{Key: "path", Label: "Caminho", Kind: KindText, Required: true, Help: "Pasta vigiada. Aceita '~' e variáveis de ambiente."},
		{Key: "enabled", Label: "Ativo", Kind: KindBool, Default: "true", Help: "Desativado, o watcher continua no arquivo mas não é vigiado."},
		{
			Key: "debounce", Label: "Debounce", Kind: KindDuration, Default: "15s", Check: positiveDuration("debounce"),
			Help: "Silêncio necessário depois da última escrita para disparar o pipeline.",
		},
		{
			Key: "max_wait", Label: "Max wait", Kind: KindDuration, Default: "60s", Check: positiveDuration("max_wait"),
			Help: "Teto de espera: dispara mesmo com escrita contínua. Não pode ser menor que o debounce.",
		},
		{
			Key: "pull_interval", Label: "Pull interval", Kind: KindDuration, Default: DefaultPullInterval, Check: checkPullInterval,
			Help: "Consulta o remoto mesmo sem alterações locais. \"0\" desativa; mínimo 30s.",
		},
		{Key: "ignore", Label: "Ignore", Kind: KindStringList, Help: "Padrões glob descartados antes do debounce."},
		{
			Key: "pipelines", Label: "Pipelines", Kind: KindPipelineRefs, Default: DefaultPipelineName,
			Help: "Pipelines disparados a cada lote de alterações. Omitido, usa o pipeline Git embutido.",
		},
	},
}

// PipelineSection descreve cada pipeline do mapa 'pipelines'. Os passos
// (steps) são editados à parte, a partir de ActionSpecs.
var PipelineSection = Section{
	Key:   "pipelines",
	Title: "Pipelines",
	Fields: []Field{
		{
			Key: "timeout", Label: "Timeout", Kind: KindDuration, Default: "120s", Check: positiveDuration("timeout"),
			Help: "Tempo máximo para a sequência inteira antes de abortar.",
		},
		{
			Key: "max_retries", Label: "Max retries", Kind: KindInt, Default: strconv.Itoa(DefaultMaxRetries),
			Check: nonNegativeInt("max_retries"),
			Help:  "Tentativas antes da falha definitiva. 0 ou omitido usa o padrão.",
		},
	},
}

// Sections lista as seções editáveis, na ordem da navegação.
var Sections = []*Section{&DaemonSection, &NotificationsSection, &WatcherSection, &PipelineSection}

// structuralKeys são chaves do schema que não viram campo de formulário porque
// a tela as trata como estrutura: a versão é fixa, e as listas/mapas são a
// própria navegação.
var structuralKeys = map[string]bool{
	"version":         true,
	"daemon":          true,
	"notifications":   true,
	"watchers":        true,
	"pipelines":       true,
	"pipelines.steps": true,
}

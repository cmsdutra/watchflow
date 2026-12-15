package config

// Registro das ações de pipeline e seus parâmetros, para montar o formulário
// de cada passo. As ações em si vivem em internal/providers/*, que importam
// este pacote; por isso a descrição é declarada aqui, e um teste em
// cmd/watchflow/config_registry_test.go confere que ela bate com os
// parâmetros que cada provider aceita (providers.ParamLister).

// ActionSpec descreve uma ação de pipeline.
type ActionSpec struct {
	Name    string
	Summary string
	// Params usa o mesmo Field do registro de campos; Key é o nome do parâmetro.
	Params []Field
}

// Param devolve o parâmetro de chave key, ou nil.
func (a *ActionSpec) Param(key string) *Field {
	for i := range a.Params {
		if a.Params[i].Key == key {
			return &a.Params[i]
		}
	}
	return nil
}

// Actions é o catálogo de ações conhecidas pela tela de Configuração, na ordem
// em que costumam aparecer num pipeline.
var Actions = []ActionSpec{
	{
		Name:    "git.check_locks",
		Summary: "Aguarda travas externas (.git/index.lock) sem nunca removê-las.",
		Params: []Field{
			{Key: "max_wait_lock", Label: "Espera máxima", Kind: KindDuration, Default: "10s", Help: "Quanto esperar a trava sumir antes de falhar."},
			{Key: "max_wait", Label: "Espera máxima (antigo)", Kind: KindDuration, Help: "Nome antigo de max_wait_lock; prefira max_wait_lock."},
			{Key: "poll_interval", Label: "Intervalo de checagem", Kind: KindDuration, Default: "200ms", Help: "De quanto em quanto tempo olhar a trava."},
		},
	},
	{
		Name:    "git.add",
		Summary: "Adiciona as alterações ao stage.",
		Params: []Field{
			{Key: "all", Label: "Árvore inteira", Kind: KindBool, Default: "true", Help: "true: git add -A; false: só os arquivos do lote que disparou o job."},
			{Key: "pathspec", Label: "Pathspec", Kind: KindText, Help: "Restringe o add a este pathspec."},
			{
				Key: "portable_paths", Label: "Nomes portáveis", Kind: KindBool, Default: "true",
				Help: "Mantém fora do commit nomes que o Windows recusa. Desligue se o repositório nunca for aberto no Windows.",
			},
		},
	},
	{
		Name:    "git.commit",
		Summary: "Cria o commit local; sem nada no stage, o passo é pulado.",
		Params: []Field{
			{
				Key: "message", Label: "Mensagem", Kind: KindText, Default: "watchflow: auto-sync {timestamp}",
				Help: "Placeholders: {timestamp} {iso_timestamp} {date} {time} {watcher} {files_count}.",
			},
			{Key: "allow_empty", Label: "Permitir vazio", Kind: KindBool, Default: "false", Help: "Força o commit mesmo sem alterações."},
		},
	},
	{
		Name:    "git.safe_sync",
		Summary: "Fetch e fast-forward ou merge de 3 vias; aborta em conflito.",
		Params: []Field{
			{Key: "remote", Label: "Remoto", Kind: KindText, Default: "origin", Help: "Remoto a consultar."},
			{Key: "branch", Label: "Branch", Kind: KindText, Help: "Omitido, usa o branch ativo do repositório."},
		},
	},
	{
		Name:    "git.push",
		Summary: "Envia os commits para o remoto.",
		Params: []Field{
			{Key: "remote", Label: "Remoto", Kind: KindText, Default: "origin", Help: "Remoto de destino."},
			{Key: "branch", Label: "Branch", Kind: KindText, Help: "Omitido, usa o branch ativo do repositório."},
			{Key: "set_upstream", Label: "Definir upstream", Kind: KindBool, Default: "false", Help: "Usa git push -u."},
		},
	},
	{
		Name:    "mirror.sync",
		Summary: "Espelhamento seletivo de 3 vias com uma pasta irmã.",
		Params: []Field{
			{Key: "target", Label: "Destino", Kind: KindText, Required: true, Help: "Pasta espelhada. Aceita '~'."},
			{
				Key: "direction", Label: "Direção", Kind: KindChoice, Default: "bidirectional",
				Choices: []string{"bidirectional", "push", "pull"},
				Help:    "bidirectional: nos dois sentidos; push: só daqui para o destino; pull: só do destino para cá.",
			},
			{Key: "include", Label: "Include", Kind: KindStringList, Help: "Globs espelhados. Vazio espelha tudo que não for excluído."},
			{Key: "exclude", Label: "Exclude", Kind: KindStringList, Help: "Globs que nunca são espelhados."},
			{Key: "delete", Label: "Propagar deleções", Kind: KindBool, Default: "true", Help: "Apaga do outro lado o que foi apagado de um lado."},
			{Key: "prune_empty_dirs", Label: "Remover pastas vazias", Kind: KindBool, Default: "true", Help: "Remove pastas que ficarem vazias após o espelho."},
			{Key: "suppress_echo", Label: "Suprimir eco", Kind: KindBool, Default: "false", Help: "Ignora os eventos que o próprio espelho gera nos arquivos que grava, evitando que um lado redispare o outro."},
			{
				Key: "only_on_local_changes", Label: "Só com alteração local", Kind: KindBool, Default: "false",
				Help: "Pula o espelho nas execuções de pull_interval sem edição local.",
			},
			{
				Key: "conflict_resolver", Label: "Resolvedor de conflitos", Kind: KindStringList, NotGlob: true,
				Help: "Programa e argumentos que decidem os conflitos do espelho (protocolo watchflow.conflict-resolver/1). Recebe o pedido e a resposta como dois últimos argumentos. Vazio: conflito para o espelho.",
			},
			{Key: "conflict_resolver_timeout", Label: "Tempo do resolvedor", Kind: KindDuration, Default: "60s", Help: "Tempo máximo do resolvedor; esgotado, o espelho para em conflito."},
			{Key: "state_file", Label: "Manifesto", Kind: KindText, Default: ".watchflow-mirror.json", Help: "Manifesto do espelho (estado local da máquina): relativo ao destino ou absoluto. Prefira um caminho fora dos repositórios."},
		},
	},
}

// LookupAction devolve a descrição da ação de nome name, ou nil se a tela não
// a conhecer (os parâmetros aparecem então como YAML cru).
func LookupAction(name string) *ActionSpec {
	for i := range Actions {
		if Actions[i].Name == name {
			return &Actions[i]
		}
	}
	return nil
}

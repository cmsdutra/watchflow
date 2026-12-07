# ADR 0001 — Tela de edição de configuração na TUI

- **Status:** proposto
- **Data:** 2026-12-07
- **Branch:** `feat/tui-config`

## Contexto

Hoje o `config.yaml` é editado à mão ou por `watchflow config add-watcher/remove-watcher`. O arquivo é longo, comentado e tem partes que precisam ficar coerentes entre si (pipelines referenciados por watchers, pares de `mirror.sync` que apontam um para o outro). Erros só aparecem no `reload` ou no próximo `start`.

Alternativas consideradas:

- **GUI separada (Wails/Fyne):** exigiria CGO ou WebView, um segundo binário e mais manutenção. Fica para depois, se a TUI não bastar.
- **Repositório separado:** inviável sem duplicar a lógica, porque `internal/config` não pode ser importado de fora do módulo.

O que já existe e será reaproveitado:

- `internal/config/editor.go` edita o YAML via `yaml.Node`, preservando comentários, e grava com `atomicWriteFile`;
- `config.LoadBytes(data, checkPathsExist)` aplica o mesmo validador do daemon;
- `config.RepoWarnings` avisa sobre pastas sem repositório Git ou sem remoto;
- `ipc.Client.Reload` devolve watchers adicionados, removidos e atualizados, além de `NeedsRestart` para mudanças na seção `daemon`;
- a TUI (`internal/tui`, Bubble Tea + Lip Gloss) já é um cliente do socket.

## Decisão

Adicionar à `watchflow tui` um modo **Configuração**, que edita o arquivo diretamente (funciona sem o daemon) e, ao salvar, aplica as mudanças por `reload` se o daemon estiver no ar.

### 1. Entrada e escopo

- Tecla **`c`** na TUI abre o modo em tela cheia, separado dos três painéis de monitoramento; **`Esc`** volta. Atalho direto: `watchflow tui --config`.
- Cobre as quatro seções do schema: `daemon`, `notifications`, `watchers` e `pipelines` (com os passos e seus parâmetros).

### 2. Layout

Navegação à esquerda, formulário à direita, avisos e atalhos embaixo:

```
┌ WatchFlow · Configuração ─────────── ~/.config/watchflow/config.yaml ● modificado ┐
│ ▸ Daemon             │ Watcher: chaos                                              │
│ ▸ Notificações       │                                                             │
│ ▾ Watchers           │   Nome            chaos                                     │
│     ● chaos          │   Caminho         ~/chaos                          ✓ repo   │
│     ● chaos-lite     │   Ativo           [x]                                       │
│     + novo watcher   │   Debounce        15s                                       │
│ ▾ Pipelines          │   Max wait        60s                                       │
│     chaos-with-lite  │ › Pull interval   2m▏                                       │
│     lite-with-chaos  │   Ignore          8 padrões                         ⏎ editar │
│     vault-git-sync ⚠ │   Pipelines       chaos-with-lite                  ⏎ editar │
│     + novo pipeline  │                                                             │
│                      │   Consulta o remoto mesmo sem alterações locais.            │
│                      │   "0" desativa; mínimo 30s.                                 │
├──────────────────────┴─────────────────────────────────────────────────────────────┤
│ ⚠ pipeline "vault-git-sync" não é usado por nenhum watcher                          │
│ Tab foco · ↑↓ campo · ⏎ editar · w salvar · u desfazer · Esc sair                   │
└─────────────────────────────────────────────────────────────────────────────────────┘
```

A ajuda abaixo do formulário vem do registro de campos (seção 6), que absorve o texto hoje espalhado nos comentários do exemplo canônico (`configs/`).

### 3. Tipos de campo

| Tipo | Campos | Edição | Validação imediata |
|---|---|---|---|
| Texto | `name`, `path`, `target`, `message`, `remote` | caixa de texto | nome único; caminho existe; ✓/⚠ repositório Git (`RepoWarnings`) |
| Duração | `debounce`, `max_wait`, `pull_interval`, `timeout` | caixa de texto | `time.ParseDuration`; `pull_interval` ≥ `MinPullInterval` ou `0` |
| Booleano | `enabled`, `on_*`, `all`, `delete`, `only_on_local_changes` | `Espaço` alterna | — |
| Escolha | `log_level`, `backend`, `direction` | `←/→` percorre as opções | `webhook` exige `webhook_url` |
| Inteiro | `max_concurrent_pipelines`, `max_retries` | caixa de texto | > 0 |
| Lista de textos | `ignore`, `include`, `exclude` | sub-editor | glob válido |
| Referência | `watchers[].pipelines` | lista de marcação com os pipelines existentes | pipeline existe |

Sub-editor de listas:

```
┌ include · chaos-with-lite / mirror.sync ──────────────┐
│   **/*.md                                             │
│ › **/*.base                                           │
│   **/*.html                                           │
│   .obsidian/snippets/*.css                            │
│   ...                                                 │
│ a adicionar · e editar · d remover · K/J mover · Esc  │
└───────────────────────────────────────────────────────┘
```

### 4. Pipelines e passos

```
Pipeline: chaos-with-lite                Timeout 120s · Max retries 5
  1  git.check_locks   max_wait_lock 10s · poll 200ms
  2  git.add           all
  3  git.commit        "watchflow: auto-sync {timestamp}"
  4  git.safe_sync     origin
  5  git.push          origin
› 6  mirror.sync       → ~/repos/chaos-lite · bidirectional · 6 incl / 15 excl
  a novo passo · ⏎ parâmetros · K/J reordenar · d remover
```

- `⏎` em um passo abre o formulário dos parâmetros daquela ação, montado a partir do registro de ações (`git.*`, `mirror.sync`).
- Parâmetros que o registro não conhece aparecem como texto YAML. Nada do arquivo fica invisível.
- Avisos de ordem (não bloqueiam): `git.add` antes de `git.check_locks`; `git.push` antes de `git.safe_sync`.

### 5. Salvar: diff, gravação e reload

Ao apertar `w`:

1. **Validação completa** do rascunho com `config.LoadBytes(rascunho, true)`. Erro bloqueia o salvamento e leva o cursor ao campo.
2. **Conferência do arquivo:** se o `config.yaml` mudou no disco desde a abertura (comparação por hash), avisa e oferece recarregar ou sobrescrever.
3. **Diff para confirmar:**
   ```
   ┌ Salvar 2 alterações? ─────────────────────────────┐
   │ watchers[chaos]                                   │
   │ -    pull_interval: "2m"                          │
   │ +    pull_interval: "1m"                          │
   │ pipelines.lite-with-chaos.steps[5].params         │
   │ +          only_on_local_changes: true            │
   │                     [s] salvar   [n] voltar       │
   └───────────────────────────────────────────────────┘
   ```
4. **Gravação:** cria `config.yaml.bak` e grava com `atomicWriteFile`.
5. **Reload**, se o daemon estiver no ar: mostra o `ReloadResponse` (watchers adicionados, removidos, atualizados). Com `NeedsRestart` preenchido, avisa que `socket_path`/`state_dir` só valem após reiniciar o serviço.

`u` desfaz alterações do rascunho. Sair com alterações não salvas pede confirmação.

### 6. Arquitetura

```
internal/config/
  yamledit.go     operações genéricas sobre yaml.Node: SetScalar(path), SetSeq,
                  InsertMapItem, DeleteAt, MoveSeqItem — preservam comentários.
                  AddWatcherYAML/RemoveWatcherYAML passam a usá-las.
  fields.go       registro de campos: caminho, tipo, padrão, ajuda, validação.
  actions.go      registro de ações: parâmetros de git.* e mirror.sync.
  lint.go         avisos não bloqueantes: pipeline sem uso, ordem de passos,
                  pares de espelho assimétricos.
internal/tui/configedit/
  model.go        estado: nó raiz, cursor, rascunho, pilha de desfazer, hash do arquivo
  form.go         renderização e edição dos campos
  listedit.go     sub-editor de listas
  save.go         diff, gravação, reload
```

Princípios:

- **Fonte única da verdade.** Os registros de campos e ações vivem em `internal/config`, ao lado do validador. Um teste percorre o schema (`Config` e structs aninhadas) e falha se algum campo `yaml` não estiver registrado, para que opção nova não fique fora da tela.
- **A edição muda a árvore de nós, não a struct.** Converter a struct de volta para YAML apagaria os comentários do arquivo.
- **Dependência nova:** `github.com/charmbracelet/bubbles` (caixa de texto, lista), do mesmo autor de Bubble Tea e Lip Gloss.

### 7. Lint de pares de espelho

Dois pipelines formam um par quando cada um tem um passo `mirror.sync` cujo `target` é o `path` do watcher que usa o outro. Para cada par, o lint compara `include`, `exclude`, `direction`, `delete`, `prune_empty_dirs` e `only_on_local_changes`, e lista as diferenças como aviso. Da tela, uma tecla copia `include`/`exclude` de uma ponta para a outra.

Caso real que motivou o aviso (config de 2026-12-07): `chaos-with-lite` e `lite-with-chaos` divergem em `only_on_local_changes` (presente só no primeiro) e em `exclude` (`.watchflow-mirror.json` só no segundo). Algumas diferenças podem ser intencionais, por isso é aviso e não erro.

O mesmo lint aponta pipelines que nenhum watcher usa.

## Plano de entrega

| Versão | Entrega |
|---|---|
| `v0.4.0` | `yamledit.go`, registros e `lint.go`; navegação somente leitura com validação e avisos; `watchflow config validate --lint` na CLI |
| `v0.5.0` | edição de daemon, notificações e watchers; salvar com diff, `.bak` e reload |
| `v0.6.0` | pipelines: passos, parâmetros por ação, sub-editor de listas, sincronização de pares de espelho |

## Fora do escopo

- Editar comentários do YAML.
- Criar novos tipos de ação.
- Editar a configuração de outra máquina.

## Consequências

- A TUI deixa de ser só cliente do socket: o modo Configuração lê e grava o arquivo local. O daemon continua sendo a única fonte de estado em execução; a TUI só pede `reload`.
- O registro de campos passa a ser obrigatório para toda opção nova do schema (garantido por teste).
- O lint também roda pela CLI, útil no Windows e em scripts, sem abrir a TUI.

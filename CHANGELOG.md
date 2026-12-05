# Changelog

Todas as mudanças notáveis do **WatchFlow** são documentadas neste arquivo.

O formato segue [Keep a Changelog](https://keepachangelog.com/pt-BR/1.1.0/), com entradas agrupadas por data enquanto o projeto não possui releases numeradas.

---

## [Não lançado]

### 2026-12-05

#### Adicionado
- **Provedor `mirror.sync` (espelhamento seletivo bidirecional):** novo backend nativo em Go (`internal/providers/mirror`) para sincronização de 3 vias (`bidirectional`, `push`, `pull`) entre a pasta vigiada e um diretório `target`, com filtros glob `include`/`exclude`, manifesto determinístico de hashes SHA-256 (`.watchflow-mirror.json`), poda de diretórios vazios, proteção anti-sobrescrita em conflitos (`CONFLICT_HALTED`) e opção `only_on_local_changes` para pular execuções vindas de `pull_interval` (#10).
- **Teste de integração multi-dispositivo (`TestMirror_HomeWorkMobileFullTopology`):** valida ponta a ponta a topologia Casa + Trabalho + Celular com dois repositórios Git bare reais (`chaos.git` e `chaos-lite.git`) e detecção de conflitos (#10).
- **Notificações nativas no Windows:** suporte a toast nativo do sistema operacional para o backend `desktop`.
- **Saneamento da fila pela CLI:** novos subcomandos `watchflow jobs discard`, `watchflow jobs retry` e `watchflow jobs prune`.

#### Corrigido
- **CI Windows — caminhos curtos 8.3 (`RUNNER~1`):** `canonicalPath` em `internal/normalizer` passou a resolver o ancestral existente mais profundo via `EvalSymlinks` (corrigindo supressão de eco após remoção e filtros `ShouldIgnore`/`IgnoresDirContents`/`Normalize`); testes de `internal/watcher` padronizados com `canonicalTempDir` (#9, #11).
- **CI Lint — `misspell`:** desabilitado o linter de inglês `misspell` em `.golangci.yml` para evitar falsos positivos em comentários em português (#8, #11).
- **Portabilidade de nomes no Windows:** `git.add` passou a barrar antes do commit nomes de arquivo inválidos no Windows (`portable_paths: true` por padrão), marcando o watcher como `DEGRADED` com aviso claro.
- **Status de saúde:** falhas persistentes de sync não deixam mais o watcher incorretamente em `HEALTHY`.

---

### 2026-11-10

#### Corrigido
- **Windows:** eliminado deadlock entre `pause` e `fsnotify` que congelava `watchflow status` e `watchflow sync`.

---

### 2026-09-15 a 2026-09-17

#### Corrigido
- **Windows:** `pause` passa a liberar os handles de monitoramento das pastas vigiadas, permitindo mover/renomear pastas sem violação de compartilhamento.
- **Core:** travamento durante o boot não reporta mais saúde falsa nem impede o `watchflow stop`.
- **Documentação:** `README.md` atualizado para cobrir o Windows em todas as seções operacionais.

---

### 2026-09-09

#### Adicionado
- **Suporte a Windows (10 1803+ / 11):** compatibilização completa da CLI, daemon, instalador (`scripts/install.ps1`), desinstalador (`scripts/uninstall.ps1`) e supervisão periódica no Agendador de Tarefas com executável GUI (`watchfloww.exe`).

#### Corrigido
- **Windows:** `start --detach` para o daemon sobreviver ao fechamento do terminal; eliminadas janelas de console piscando em comandos `git` e nos disparos do Agendador; instalador não aborta mais quando o binário está em uso.

---

### 2026-09-04 a 2026-09-05

#### Adicionado
- **Consulta periódica (`pull_interval`):** sincronização bidirecional automática mesmo sem alterações locais.
- **Recarga a quente (`watchflow reload`):** aplica alterações de watchers e pipelines sem derrubar o daemon.
- **Painel interativo (`watchflow tui`):** monitoramento em tempo real no terminal com Bubble Tea.
- **CLI operacional e diagnóstico:** `watchflow doctor` (checagem de Git, `inotify`, systemd, WAL do SQLite e merge drivers), `watchflow logs`, `watchflow jobs` e `watchflow runs`.
- **Notificações e logging:** alertas de conflito e erro (`desktop`, `log`, `webhook`) e logs estruturados em JSON com supressão automática de credenciais.
- **Instalação assistida:** `./install.sh`, `scripts/uninstall.sh` e unit `systemd --user`.
- **Núcleo do MVP:** monitoramento recursivo (`fsnotify`), normalização/supressão de eco por hash de conteúdo, debouncer com contrapressão, fila persistente em SQLite e protocolo `git.safe_sync` sem `git pull` cego nem `--force`.

#### Corrigido
- Retenção e truncamento do WAL do SQLite no encerramento gracioso, contenção entre workers, tratamento de disputa de ref remoto como falha transitória e proteção contra perda de arquivos criados em subdiretórios recém-criados.

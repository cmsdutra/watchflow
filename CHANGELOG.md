# Changelog

Todas as mudanças notáveis do **WatchFlow** são documentadas neste arquivo.

O formato segue [Keep a Changelog](https://keepachangelog.com/pt-BR/1.1.0/) e o projeto adota [Versionamento Semântico](https://semver.org/lang/pt-BR/) (`vMAIOR.MENOR.CORREÇÃO`). Na série `0.x`, funcionalidades novas e mudanças incompatíveis sobem o MENOR; correções sobem a CORREÇÃO; mudanças só de documentação não geram versão.

---

## [Não lançado]

---

## [0.8.0] - 2026-12-15

#### Adicionado
- **Resolvedor de conflitos do espelho (`conflict_resolver`):** o `mirror.sync` pode entregar os conflitos que o histórico do Git não explica a um programa escolhido por quem instala, pelo protocolo `watchflow.conflict-resolver/1` (pedido e resposta em JSON; seção "Resolvedor de conflitos do espelho" do README e esquema em `schemas/conflict-resolver.schema.json`). O pedido traz as versões de cada lado e a base, recuperada do histórico do Git pelo hash do manifesto. A resposta escolhe, por conflito, `take_a`, `take_b`, `write`, `delete` ou `halt`, e pode criar arquivos novos (ex.: cópia de conflito). Tudo ou nada: falha, tempo esgotado, resposta inválida ou um único `halt` param o espelho como antes, sem tocar no disco. Os lados são conferidos de novo antes de gravar, e a pasta do pedido fica guardada por 30 dias. Novo parâmetro `conflict_resolver_timeout` (padrão 60s).

#### Corrigido
- **Conflito falso após período com o daemon parado:** quando outra máquina publicava uma nota nos dois repositórios do par e ela era depois editada em um só (por exemplo, no celular), o daemon, ao religar, recebia por pull uma versão diferente em cada pasta. Sem base comum no manifesto, o `mirror.sync` parava em `CONFLICT_HALTED`. Agora, antes de acusar conflito, ele consulta o histórico do Git: se a versão atual de um lado já está no histórico do outro, e não o contrário, só o outro avançou, e a versão dele é copiada. O conteúdo substituído está sempre num commit do lado vencedor. Edições independentes, remoções e casos ambíguos continuam parando em conflito.
- Testes de integração do espelho não falham mais em Windows com `core.autocrlf=true`.

---

## [0.7.1] - 2026-12-12

#### Corrigido
- **Pull tratado como edição local (#22):** a supressão de eco do `git.safe_sync` não cobria a remoção do caminho antigo de um arquivo movido, as pastas criadas ou removidas pelo pull nem os arquivos com acento no nome. Esses eventos viravam um job de edição local, que disparava o `mirror.sync` apesar de `only_on_local_changes` e, com os dois repositórios do par atualizados em momentos diferentes, parava os watchers em `CONFLICT_HALTED` sem haver conflito. No Windows, o aviso de escrita que o sistema emite na pasta quando algo muda dentro dela também deixou de contar como edição.
- **Manifesto do espelho parado no tempo (#23):** quando os dois repositórios do par eram atualizados só por pull, o manifesto não registrava as versões novas, e a mudança seguinte de um lado só parecia conflito. Agora, ao pular o espelho por `only_on_local_changes`, o `mirror.sync` registra os arquivos trazidos pelo pull que já estão iguais nas duas pastas. Nada é copiado nem removido.

#### Documentação
- README: espelho com duas máquinas ligadas ao mesmo tempo e fim de linha igual nos dois repositórios do par.

---

## [0.7.0] - 2026-12-09

#### Corrigido
- **Conflito falso ao editar durante o espelho (#20):** o `mirror.sync` gravava no manifesto o hash da varredura, e não o do conteúdo copiado. Um arquivo salvo entre a varredura e a cópia deixava o destino com uma versão e o manifesto com o hash de outra; na execução seguinte nenhum lado batia com o manifesto, e o watcher parava em `CONFLICT_HALTED`. O manifesto agora registra o hash dos bytes copiados; a edição seguinte aparece como mudança de um lado só.
- **Manifesto na origem era espelhado (#18):** com `state_file` absoluto dentro da pasta do watcher (a ponta do par bidirecional em que o manifesto compartilhado é a origem), um `include` amplo copiava o manifesto para o outro lado. O manifesto agora fica fora do espelho nas duas pastas, e o `exclude` manual deixa de ser necessário.
- **Manifesto versionado pelo `git.add` (#17):** gravado dentro de um repositório Git, o manifesto vai para `.git/info/exclude`. Se já estiver rastreado, o log e o `config validate --lint` avisam e indicam a migração (README, seção do `mirror.sync`).
- **Lint de pares de espelho (#19):** `only_on_local_changes` não é mais comparado (a assimetria é a configuração recomendada) e entradas de `exclude` que só cobrem o manifesto não contam como divergência. Em compensação, o lint avisa quando as duas pontas usam manifestos diferentes.
- TUI: avisos com palavras maiores que a tela (ex.: caminhos absolutos) são quebrados em vez de estourar a largura.

#### Alterado
- O manifesto do `mirror.sync` deixa de viajar pelo Git: cada máquina mantém o seu. Uma máquina nova o monta na primeira sincronização, que deve ser feita com as duas pastas em dia.

---

## [0.6.1] - 2026-12-08

#### Alterado
- Desenvolvimento: o `make lint` e o CI usam o golangci-lint v2 (versão fixada em `GOLANGCI_LINT_VERSION` no `Makefile`); o `make lint` avisa quando a versão instalada é outra.

#### Corrigido
- **Gravar a configuração não reformata mais o arquivo:** `config add-watcher`, `config remove-watcher` e o modo Configuração da TUI alteram só as linhas editadas. Linhas em branco, o alinhamento dos comentários à direita e as quebras de linha (LF ou CRLF) ficam como estavam. Se a edição não puder ser aplicada linha a linha com segurança, o arquivo é regravado pelo encoder, como antes, e a TUI avisa. O diff da TUI agora mostra exatamente o que muda no disco.

---

## [0.6.0] - 2026-12-08

#### Adicionado
- **Edição de pipelines no modo Configuração da TUI:** criar (`n`, com os passos Git do pipeline embutido), renomear (atualizando os watchers que o usam) e remover (`d`, recusado enquanto algum watcher o usar); editar `timeout` e `max_retries`.
- **Passos:** adicionar (`a`, escolhendo a ação numa lista), remover (`d`) e reordenar (`K`/`J`); `⏎` abre o formulário do passo, montado a partir dos parâmetros que a ação aceita, com os padrões visíveis. Parâmetros desconhecidos aparecem como YAML.
- **Editor de listas** para `ignore`, `include` e `exclude`: adicionar, editar, remover e mover itens, com validação do glob e recusa de repetidos.
- **Pares de espelho:** no formulário de um passo `mirror.sync` que forma par com outro, `⏎` em "Par de espelho" copia `include` e `exclude` para a outra ponta.
- Depois de salvar, o resumo do reload lista também pipelines e notificações alterados.

---

## [0.5.1] - 2026-12-08

#### Corrigido
- **`watchflow reload` omitia pipelines alterados (#12):** mudar só a definição de um pipeline (por exemplo, o `include` de um `mirror.sync`) era aplicado, mas a mensagem dizia `0 atualizado(s)`. A resposta agora lista os pipelines adicionados, removidos e alterados, indica se as notificações mudaram e diz "nenhuma alteração" quando nada mudou. A CLI mostra os pipelines (`~ pipeline nome`), e o log estruturado `configuração recarregada` ganha os mesmos campos.

---

## [0.5.0] - 2026-12-08

#### Adicionado
- **Edição no modo Configuração da TUI** (`watchflow tui` → `c`, ou `watchflow config edit`): daemon, notificações e watchers agora são editáveis. Texto, duração e número abrem uma caixa de texto validada enquanto se digita; booleanos alternam com `Espaço`; campos de escolha percorrem as opções com `←/→`; `x` volta o campo ao padrão; os pipelines de um watcher são marcados numa lista. Watchers podem ser criados (`n`, com os mesmos padrões de `config add-watcher`) e removidos (`d`, com confirmação). `u` desfaz. A validação do daemon e os avisos do lint são refeitos a cada alteração.
- **Salvar com conferência** (`w`): o rascunho é validado com as regras do daemon e, se houver erro, o cursor vai ao campo. Se o arquivo mudou no disco desde a abertura, a tela oferece reler ou sobrescrever. As diferenças aparecem para confirmação, o arquivo anterior fica em `config.yaml.bak` (com as mesmas permissões) e, se o daemon estiver no ar, a configuração é recarregada, com o resumo dos watchers afetados e o aviso de reiniciar quando a seção `daemon` mudou. Sair com alterações não salvas pede confirmação.

#### Alterado
- Nova dependência: `github.com/charmbracelet/bubbles` (caixa de texto).

#### Conhecido
- Gravar pelo modo Configuração reserializa o YAML: os comentários são mantidos, mas linhas em branco entre seções somem e comentários à direita perdem o alinhamento em coluna, como já acontecia em `config add-watcher`. A tela avisa antes de salvar.

---

## [0.4.0] - 2026-12-08

#### Adicionado
- **`watchflow config validate --lint`:** aponta pipelines que nenhum watcher usa, passos fora da ordem segura (`git.add` antes de `git.check_locks`, `git.push` antes de `git.safe_sync`) e pares de espelho (`mirror.sync` de ida e volta) com `include`, `exclude`, `direction`, `delete`, `prune_empty_dirs` ou `only_on_local_changes` diferentes em cada ponta. Os avisos não mudam o código de saída.
- **Modo Configuração da TUI (somente leitura):** a tecla `c` em `watchflow tui`, ou o comando `watchflow config edit`, abre o `config.yaml` em tela cheia com navegação por seção, watcher e pipeline. Cada opção aparece com o valor efetivo (inclusive padrões omitidos), a ajuda do campo e o erro de validação, se houver. O caminho de cada watcher mostra se a pasta existe, é repositório Git e tem remoto. Os avisos do lint marcam os itens afetados. Chaves e ações desconhecidas aparecem como YAML cru. Não exige o daemon.
- **Base do modo Configuração da TUI:** operações genéricas de edição do `config.yaml` que preservam comentários (`internal/config/yamledit.go`), registro de campos do schema e catálogo de ações com seus parâmetros, ambos conferidos por teste contra o schema e os providers.

---

## [0.3.1] - 2026-12-07

#### Corrigido
- **Versão:** o build (`Makefile` e `scripts/install.ps1`) remove o `v` das tags, evitando `WatchFlow vv0.3.1` em `watchflow version`.

#### Documentação
- `CHANGELOG.md` do repositório, com as versões anteriores reconstituídas a partir do histórico.

---

## [0.3.0] - 2026-12-05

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

## [0.2.2] - 2026-11-10

#### Corrigido
- **Windows:** eliminado deadlock entre `pause` e `fsnotify` que congelava `watchflow status` e `watchflow sync`.

---

## [0.2.1] - 2026-09-17

#### Corrigido
- **Windows:** `pause` passa a liberar os handles de monitoramento das pastas vigiadas, permitindo mover/renomear pastas sem violação de compartilhamento.
- **Core:** travamento durante o boot não reporta mais saúde falsa nem impede o `watchflow stop`.
- **Documentação:** `README.md` atualizado para cobrir o Windows em todas as seções operacionais.

---

## [0.2.0] - 2026-09-09

#### Adicionado
- **Edição do config pela CLI:** `watchflow config add-watcher` e `watchflow config remove-watcher` incluem e removem pastas vigiadas no `config.yaml`.
- **Suporte a Windows (10 1803+ / 11):** compatibilização completa da CLI, daemon, instalador (`scripts/install.ps1`), desinstalador (`scripts/uninstall.ps1`) e supervisão periódica no Agendador de Tarefas com executável GUI (`watchfloww.exe`).

#### Corrigido
- **Windows:** `start --detach` para o daemon sobreviver ao fechamento do terminal; eliminadas janelas de console piscando em comandos `git` e nos disparos do Agendador; instalador não aborta mais quando o binário está em uso.

---

## [0.1.0] - 2026-09-05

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

[Não lançado]: https://github.com/cmsdutra/watchflow/compare/v0.8.0...HEAD
[0.8.0]: https://github.com/cmsdutra/watchflow/compare/v0.7.1...v0.8.0
[0.7.1]: https://github.com/cmsdutra/watchflow/compare/v0.7.0...v0.7.1
[0.7.0]: https://github.com/cmsdutra/watchflow/compare/v0.6.1...v0.7.0
[0.6.1]: https://github.com/cmsdutra/watchflow/compare/v0.6.0...v0.6.1
[0.6.0]: https://github.com/cmsdutra/watchflow/compare/v0.5.1...v0.6.0
[0.5.1]: https://github.com/cmsdutra/watchflow/compare/v0.5.0...v0.5.1
[0.5.0]: https://github.com/cmsdutra/watchflow/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/cmsdutra/watchflow/compare/v0.3.1...v0.4.0
[0.3.1]: https://github.com/cmsdutra/watchflow/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/cmsdutra/watchflow/compare/v0.2.2...v0.3.0
[0.2.2]: https://github.com/cmsdutra/watchflow/compare/v0.2.1...v0.2.2
[0.2.1]: https://github.com/cmsdutra/watchflow/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/cmsdutra/watchflow/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/cmsdutra/watchflow/releases/tag/v0.1.0

package git

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/watchflow/watchflow/internal/providers"
)

// invalidPathRe captura o caminho em "error: invalid path 'a /b.md'", a forma
// como o Git for Windows recusa o checkout de um nome que o NTFS não aceita.
var invalidPathRe = regexp.MustCompile(`invalid path '([^']*)'`)

// invalidPathFailure reconhece um merge recusado por caminho inválido no
// Windows e devolve uma falha fatal que diz o que fazer; para qualquer outro
// erro devolve (nil, nil).
//
// Sem isto o usuário via só "invalid path" e o pull falhava a cada ciclo. A
// correção não está nesta máquina: o arquivo precisa ser renomeado ou removido
// onde ele pode existir (Linux, macOS ou a interface web do remoto).
func invalidPathFailure(err error) (*providers.StepResult, error) {
	if err == nil {
		return nil, nil
	}
	m := invalidPathRe.FindStringSubmatch(err.Error())
	if m == nil {
		return nil, nil
	}

	path := m[1]
	why := windowsPathProblem(path)
	if why == "" {
		why = "não é aceito pelo Windows"
	}
	msg := fmt.Sprintf("o remoto tem um arquivo cujo nome não pode existir no Windows: '%s' (%s). "+
		"Renomeie ou remova esse arquivo numa máquina Linux/macOS ou na interface web do repositório; "+
		"o sync desta máquina volta sozinho no pull seguinte. Erro do git: %v", path, why, err)
	return &providers.StepResult{Success: false, ErrorMessage: msg}, errors.New(msg)
}

// Regras de nome que o Git for Windows impõe no checkout (core.protectNTFS,
// ativo por padrão). Um caminho que as viola entra sem reclamação num commit
// feito no Linux ou no macOS e depois trava todo pull da máquina Windows:
// 'git merge' recusa o checkout com "invalid path" (issue #7, 2026-11-21).

// windowsReservedChars não podem aparecer em nenhum componente do caminho.
// A barra invertida é separador no Windows: "a\b.md" vira duas pastas.
const windowsReservedChars = `<>:"|?*\`

// windowsReservedNames são nomes de dispositivo do DOS. Valem sem distinção de
// maiúsculas e com qualquer extensão: "con.md" e "Aux.tar.gz" são inválidos.
var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// windowsPathProblem diz por que um caminho do repositório (separado por '/',
// como o Git o grava) não pode existir numa máquina Windows, ou devolve "" se
// ele pode.
func windowsPathProblem(path string) string {
	for _, comp := range strings.Split(path, "/") {
		if comp == "" {
			continue
		}
		if p := windowsComponentProblem(comp); p != "" {
			return fmt.Sprintf("'%s' %s", comp, p)
		}
	}
	return ""
}

func windowsComponentProblem(comp string) string {
	switch comp[len(comp)-1] {
	case ' ':
		return "termina em espaço"
	case '.':
		return "termina em ponto"
	}

	for _, r := range comp {
		if r < 0x20 {
			return fmt.Sprintf("contém caractere de controle (0x%02X)", r)
		}
		if strings.ContainsRune(windowsReservedChars, r) {
			return fmt.Sprintf("contém o caractere reservado '%c'", r)
		}
	}

	// O Windows ignora o que vem depois do primeiro ponto e espaços à direita
	// ao reconhecer um dispositivo: "nul.txt" e "NUL .md" abrem o dispositivo.
	base := comp
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimRight(base, " ")
	if windowsReservedNames[strings.ToUpper(base)] {
		return fmt.Sprintf("usa o nome reservado '%s'", strings.ToUpper(base))
	}
	return ""
}

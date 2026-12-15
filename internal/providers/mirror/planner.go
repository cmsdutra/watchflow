package mirror

import (
	"fmt"
	"sort"
)

// Direction controla o sentido do espelhamento entre BasePath (A) e Target (B).
type Direction string

// Modos de direção suportados pelo espelhamento.
const (
	DirectionBidirectional Direction = "bidirectional"
	DirectionPush          Direction = "push"
	DirectionPull          Direction = "pull"
)

// PlanOptions parametriza o cálculo do plano de sincronização.
type PlanOptions struct {
	Direction Direction
	Delete    bool
}

// Conflict descreve uma divergência em que ambos os lados mudaram o mesmo
// arquivo desde o último espelhamento (ou ambos o criaram com conteúdos distintos).
type Conflict struct {
	RelPath string
	Reason  string
	// Kind classifica o conflito para o resolvedor externo (ver resolver.go).
	Kind ConflictKind
}

// ConflictKind é o tipo do conflito, estável entre versões: faz parte do
// protocolo do resolvedor externo.
type ConflictKind string

// Tipos de conflito do espelho bidirecional.
const (
	// ConflictModifiedBoth: os dois lados mudaram o arquivo desde a base.
	ConflictModifiedBoth ConflictKind = "modified_both"
	// ConflictCreatedBoth: o arquivo não tinha base e surgiu nos dois lados com conteúdos diferentes.
	ConflictCreatedBoth ConflictKind = "created_both"
	// ConflictDeletedInA: removido na origem (A) e modificado no destino (B).
	ConflictDeletedInA ConflictKind = "deleted_in_a"
	// ConflictDeletedInB: modificado na origem (A) e removido no destino (B).
	ConflictDeletedInB ConflictKind = "deleted_in_b"
)

// SyncPlan consolida todas as operações calculadas em memória antes de tocar
// qualquer arquivo no disco. Se len(Conflicts) > 0, nenhuma operação deve ser
// aplicada.
type SyncPlan struct {
	CopyAtoB  []string
	CopyBtoA  []string
	DeleteA   []string
	DeleteB   []string
	Conflicts []Conflict
	NextState map[string]string
}

// HasChanges indica se há ao menos uma cópia ou remoção a aplicar no disco.
func (p *SyncPlan) HasChanges() bool {
	return len(p.CopyAtoB) > 0 || len(p.CopyBtoA) > 0 || len(p.DeleteA) > 0 || len(p.DeleteB) > 0
}

// Plan calcula o plano de sincronização de 3 vias entre o manifesto anterior
// (base) e os snapshots atuais de A (BasePath) e B (Target).
//
// Função pura: não acessa disco e não modifica os mapas de entrada.
func Plan(base, filesA, filesB map[string]string, opts PlanOptions) *SyncPlan {
	if opts.Direction == "" {
		opts.Direction = DirectionBidirectional
	}

	allPaths := collectUnionKeys(base, filesA, filesB)
	plan := &SyncPlan{
		NextState: make(map[string]string, len(allPaths)),
	}

	for _, rel := range allPaths {
		hBase := base[rel]
		hA := filesA[rel]
		hB := filesB[rel]

		switch opts.Direction {
		case DirectionPush:
			planPush(plan, rel, hBase, hA, hB, opts.Delete)
		case DirectionPull:
			planPull(plan, rel, hBase, hA, hB, opts.Delete)
		default:
			planBidirectional(plan, rel, hBase, hA, hB, opts.Delete)
		}
	}

	return plan
}

func planBidirectional(plan *SyncPlan, rel, hBase, hA, hB string, allowDelete bool) {
	// Caso 1: ambos os lados já estão idênticos (inclusive ambos ausentes).
	if hA == hB {
		if hA != "" {
			plan.NextState[rel] = hA
		}
		return
	}

	// Arquivo novo (não existia na última sincronização).
	if hBase == "" {
		switch {
		case hA != "" && hB == "":
			plan.CopyAtoB = append(plan.CopyAtoB, rel)
			plan.NextState[rel] = hA
		case hA == "" && hB != "":
			plan.CopyBtoA = append(plan.CopyBtoA, rel)
			plan.NextState[rel] = hB
		default:
			// Ambos criados independentemente com conteúdos distintos.
			plan.Conflicts = append(plan.Conflicts, Conflict{
				RelPath: rel,
				Reason:  "criado nos dois lados com conteúdos diferentes",
				Kind:    ConflictCreatedBoth,
			})
		}
		return
	}

	// Arquivo já rastreado (hBase != "").
	aUnchanged := hA == hBase
	bUnchanged := hB == hBase

	switch {
	case aUnchanged && hB != "":
		// Modificado apenas em B.
		plan.CopyBtoA = append(plan.CopyBtoA, rel)
		plan.NextState[rel] = hB

	case bUnchanged && hA != "":
		// Modificado apenas em A.
		plan.CopyAtoB = append(plan.CopyAtoB, rel)
		plan.NextState[rel] = hA

	case aUnchanged && hB == "":
		// Removido em B, intocado em A.
		if allowDelete {
			plan.DeleteA = append(plan.DeleteA, rel)
		} else {
			// Mantém A intacto e preserva hBase para não reclassificar A como novo.
			plan.NextState[rel] = hBase
		}

	case bUnchanged && hA == "":
		// Removido em A, intocado em B.
		if allowDelete {
			plan.DeleteB = append(plan.DeleteB, rel)
		} else {
			plan.NextState[rel] = hBase
		}

	default:
		// Ambos divergiram de hBase (edição simultânea ou edição vs. deleção).
		reason, kind := "modificado nos dois lados desde a última sincronização", ConflictModifiedBoth
		if hA == "" {
			reason, kind = "removido na origem e modificado no destino", ConflictDeletedInA
		} else if hB == "" {
			reason, kind = "modificado na origem e removido no destino", ConflictDeletedInB
		}
		plan.Conflicts = append(plan.Conflicts, Conflict{
			RelPath: rel,
			Reason:  reason,
			Kind:    kind,
		})
	}
}

func planPush(plan *SyncPlan, rel, hBase, hA, hB string, allowDelete bool) {
	switch {
	case hA != "" && hA == hB:
		plan.NextState[rel] = hA
	case hA != "":
		plan.CopyAtoB = append(plan.CopyAtoB, rel)
		plan.NextState[rel] = hA
	case hA == "" && hB != "":
		if allowDelete {
			plan.DeleteB = append(plan.DeleteB, rel)
		} else if hBase != "" {
			plan.NextState[rel] = hBase
		}
	}
}

func planPull(plan *SyncPlan, rel, hBase, hA, hB string, allowDelete bool) {
	switch {
	case hB != "" && hA == hB:
		plan.NextState[rel] = hB
	case hB != "":
		plan.CopyBtoA = append(plan.CopyBtoA, rel)
		plan.NextState[rel] = hB
	case hB == "" && hA != "":
		if allowDelete {
			plan.DeleteA = append(plan.DeleteA, rel)
		} else if hBase != "" {
			plan.NextState[rel] = hBase
		}
	}
}

func collectUnionKeys(maps ...map[string]string) []string {
	seen := make(map[string]bool)
	for _, m := range maps {
		for k := range m {
			seen[k] = true
		}
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func formatConflicts(conflicts []Conflict) string {
	if len(conflicts) == 0 {
		return ""
	}
	if len(conflicts) == 1 {
		return fmt.Sprintf("conflito de espelhamento em '%s': %s", conflicts[0].RelPath, conflicts[0].Reason)
	}
	msg := fmt.Sprintf("conflito de espelhamento em %d arquivos:", len(conflicts))
	limit := len(conflicts)
	if limit > 5 {
		limit = 5
	}
	for i := 0; i < limit; i++ {
		msg += fmt.Sprintf(" '%s' (%s);", conflicts[i].RelPath, conflicts[i].Reason)
	}
	if len(conflicts) > limit {
		msg += fmt.Sprintf(" e mais %d", len(conflicts)-limit)
	}
	return msg
}

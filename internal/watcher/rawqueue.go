package watcher

import (
	"sync"

	"github.com/fsnotify/fsnotify"
)

// rawQueueWarnAt é o tamanho a partir do qual o pump avisa que o processamento
// ficou para trás. É só diagnóstico: a fila não descarta nada.
const rawQueueWarnAt = 50_000

// rawQueue é uma fila FIFO sem limite entre o pump e o eventLoop.
//
// Ser ilimitada é deliberado. Um limite obrigaria o pump a escolher entre
// bloquear — reintroduzindo o deadlock com o fsnotify que ele existe para
// eliminar — ou descartar eventos, perdendo alterações do usuário em silêncio.
// Na prática ela só cresce durante rajadas (mover uma pasta grande, checkout) e
// é esvaziada logo em seguida.
type rawQueue struct {
	mu     sync.Mutex
	items  []fsnotify.Event
	closed bool
	signal chan struct{}
}

func newRawQueue() *rawQueue {
	return &rawQueue{signal: make(chan struct{}, 1)}
}

// push enfileira sem bloquear e devolve o tamanho resultante da fila.
func (q *rawQueue) push(ev fsnotify.Event) int {
	q.mu.Lock()
	q.items = append(q.items, ev)
	n := len(q.items)
	q.mu.Unlock()
	q.notify()
	return n
}

// close sinaliza que não haverá mais eventos.
func (q *rawQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.notify()
}

// ready dispara quando há eventos novos ou a fila foi fechada.
func (q *rawQueue) ready() <-chan struct{} {
	return q.signal
}

// drain retira tudo o que está enfileirado. open é false depois de close.
func (q *rawQueue) drain() (batch []fsnotify.Event, open bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	batch, q.items = q.items, nil
	return batch, !q.closed
}

func (q *rawQueue) notify() {
	select {
	case q.signal <- struct{}{}:
	default:
	}
}

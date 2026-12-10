package core

const incomingQueueSize = 1024

// IncomingMessage describes a committed live incoming message eligible for a desktop alert.
type IncomingMessage struct {
	Provider  string `json:"provider"`
	ChatID    string `json:"chatID"`
	MessageID string `json:"messageID"`
	Sender    string `json:"sender"`
	Text      string `json:"text"`
	Title     string `json:"title"`
}

// SubscribeIncoming delivers each arrival after subscription. A stalled subscriber
// is disconnected once its backlog fills so it cannot delay network providers.
func (e *Engine) SubscribeIncoming() (<-chan IncomingMessage, <-chan struct{}, func()) {
	queue := make(chan IncomingMessage, incomingQueueSize)
	done := make(chan struct{})
	e.mu.Lock()
	e.incoming[queue] = done
	e.mu.Unlock()
	return queue, done, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if _, attached := e.incoming[queue]; attached {
			e.closeIncomingLocked(queue, done)
		}
	}
}

func (e *Engine) publishIncomingLocked(message IncomingMessage) {
	for queue, done := range e.incoming {
		select {
		case queue <- message:
		default:
			e.closeIncomingLocked(queue, done)
		}
	}
}

func (e *Engine) closeIncomingLocked(queue chan IncomingMessage, done chan struct{}) {
	delete(e.incoming, queue)
	close(done)
	close(queue)
}

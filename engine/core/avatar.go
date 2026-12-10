package core

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"
)

type avatarResult struct {
	Image []byte `json:"image,omitempty"`
}

type avatarRequest struct {
	done   chan struct{}
	result avatarResult
	err    error
}

// One loader per account. Never serialize slow network calls on the engine mutex.
type avatarLoader struct {
	source AvatarProvider
	slots  chan struct{}
	mu     sync.Mutex
	active map[string]*avatarRequest
}

func newAvatarLoader(source AvatarProvider) *avatarLoader {
	return &avatarLoader{source: source, slots: make(chan struct{}, 3), active: make(map[string]*avatarRequest)}
}

func (e *Engine) avatar(ctx context.Context, provider, peer string) (avatarResult, error) {
	var known bool
	err := e.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chats WHERE provider=? AND id=?)
        OR EXISTS(SELECT 1 FROM messages WHERE provider=? AND sender_id=? AND outgoing=0)`, provider, peer, provider, peer).Scan(&known)
	if err != nil {
		return avatarResult{}, err
	}
	if !known || peer == "" {
		return avatarResult{}, errors.New("Profilo sconosciuto")
	}
	loader := e.avatars[provider]
	if loader == nil {
		return avatarResult{}, nil
	}

	loader.mu.Lock()
	if running := loader.active[peer]; running != nil {
		loader.mu.Unlock()
		select {
		case <-ctx.Done():
			return avatarResult{}, ctx.Err()
		case <-running.done:
			return running.result, running.err
		}
	}
	job := &avatarRequest{done: make(chan struct{})}
	loader.active[peer] = job
	loader.mu.Unlock()

	job.result, job.err = loader.load(ctx, e, provider, peer)
	loader.mu.Lock()
	delete(loader.active, peer)
	close(job.done)
	loader.mu.Unlock()
	return job.result, job.err
}

func (a *avatarLoader) load(ctx context.Context, e *Engine, provider, peer string) (avatarResult, error) {
	var image []byte
	err := e.store.db.QueryRowContext(ctx, `SELECT image FROM avatars WHERE provider=? AND peer=? AND expires>unixepoch()`, provider, peer).Scan(&image)
	if err == nil {
		return avatarResult{Image: image}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return avatarResult{}, err
	}
	if !e.ready(provider) {
		return avatarResult{}, nil
	}
	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	case <-ctx.Done():
		return avatarResult{}, ctx.Err()
	}
	fetch, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	image, err = a.source.Avatar(fetch, peer)
	if err != nil || len(image) > 512<<10 {
		// Transient failures must not hide a newly available photo or reveal a signed URL.
		return avatarResult{}, errors.New("Foto del profilo non disponibile")
	}
	ttl := 24 * time.Hour
	if len(image) == 0 {
		ttl = time.Hour
	}
	_, err = e.store.db.ExecContext(ctx, `INSERT OR REPLACE INTO avatars(provider,peer,image,expires) VALUES(?,?,?,?)`,
		provider, peer, image, time.Now().Add(ttl).Unix())
	return avatarResult{Image: image}, err
}

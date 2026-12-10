package telegram

import (
	"context"
	"encoding/hex"
	"strconv"
	"strings"

	"chapp/core"
	"github.com/gotd/td/tgerr"
)

// The daemon build supplies these strings with the linker's -X option.
var buildAPIID, buildAPIHash string

const configureBuild = "Imposta TELEGRAM_API_ID e TELEGRAM_API_HASH in .env.local e ricompila Chapp."

type apiCredentials struct {
	id   int
	hash string
}

func openConnection(ctx context.Context, emit func(core.Event), connect func(context.Context, apiCredentials) (*connection, error)) (*connection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rawID, hash := strings.TrimSpace(buildAPIID), strings.TrimSpace(buildAPIHash)
	if rawID == "" || hash == "" {
		status(emit, "unconfigured", configureBuild, "")
		return nil, nil
	}
	id, idErr := strconv.ParseInt(rawID, 10, 32)
	validHash := false
	if len(hash) == 32 {
		var decoded [16]byte
		_, err := hex.Decode(decoded[:], []byte(hash))
		validHash = err == nil
	}
	if idErr != nil || id < 1 || !validHash {
		status(emit, "error", "Le credenziali API Telegram di questa build non sono valide. "+configureBuild, "")
		return nil, nil
	}

	status(emit, "connecting", "Connessione a Telegram…", "")
	conn, err := connect(ctx, apiCredentials{id: int(id), hash: strings.ToLower(hash)})
	if tgerr.Is(err, "API_ID_INVALID", "API_HASH_INVALID", "CONNECTION_API_ID_INVALID", "API_ID_PUBLISHED_FLOOD") {
		status(emit, "error", "Telegram ha rifiutato le credenziali API di questa build. "+configureBuild, "")
		return nil, nil
	}
	return conn, err
}

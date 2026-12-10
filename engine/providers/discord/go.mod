module chapp/discord

go 1.26.0

require (
	chapp/core v0.0.0
	github.com/coder/websocket v1.8.15
)

require github.com/mattn/go-sqlite3 v1.14.32 // indirect

replace chapp/core => ../../core

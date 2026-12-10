.PHONY: build demo live test smoke stop-demo stop-live

build:
	@./scripts/build.sh

demo: build
	@CHAPP_MODE=demo ./build/Chapp.app/Contents/MacOS/ChappDesktop

live: build
	@CHAPP_MODE=live ./build/Chapp.app/Contents/MacOS/ChappDesktop

test: export CHAPP_MODE := demo
test:
	python3 scripts/test_build_engine.py
	go -C engine/core test ./...
	go -C engine/providers/whatsapp test ./...
	go -C engine/providers/telegram test ./...
	go -C engine/providers/discord test ./...
	go -C engine/host test ./...
	./desktop/test.sh

smoke: export CHAPP_MODE := demo
smoke: build
	python3 scripts/smoke.py

stop-demo:
	CHAPP_MODE=demo build/Chapp.app/Contents/MacOS/chapp stop

stop-live:
	CHAPP_MODE=live build/Chapp.app/Contents/MacOS/chapp stop

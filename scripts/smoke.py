"""Exercise the shipped binary through its normal client interface, on an isolated demo."""
import json
import os
from pathlib import Path
import queue
import subprocess
import tempfile
import threading
import time
from uuid import uuid4

BINARY = Path(__file__).resolve().parents[1] / "build/Chapp.app/Contents/MacOS/chapp"


class Client:
    def __init__(self, env):
        self.process = subprocess.Popen(
            [BINARY, "ipc"], env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
            text=True, encoding="utf-8", bufsize=1,
        )
        self.lines = queue.Queue()
        self.changes = 0
        self.incoming = []
        self.reader = threading.Thread(target=self._read, daemon=True)
        self.reader.start()

    def _read(self):
        for line in self.process.stdout:
            self.lines.put(json.loads(line))
        self.lines.put(None)

    def next(self):
        item = self.lines.get(timeout=12)
        if item is None:
            raise RuntimeError("Il processo IPC ha chiuso la connessione")
        if item.get("event") == "changed":
            self.changes += 1
        elif item.get("event") == "incoming":
            self.incoming.append(item)
        return item

    def wait_change(self, since):
        while self.changes == since:
            self.next()

    def request(self, method, **args):
        key = uuid4().hex
        self.process.stdin.write(json.dumps(dict(id=key, method=method, **args)) + "\n")
        self.process.stdin.flush()
        while True:
            item = self.next()
            if item.get("id") == key:
                if "error" in item:
                    raise RuntimeError(item["error"])
                return item["result"]

    def close(self):
        self.process.stdin.close()
        self.process.wait(timeout=5)
        self.reader.join(timeout=2)
        self.process.stdout.close()


def smoke(env, directory):
    cli = Client(env)
    route = dict(provider="whatsapp", chatID="giulia")
    try:
        revision = cli.changes
        snap = cli.request("snapshot")
        assert snap["mode"] == "demo" and len(snap["chats"]) == 8
        while not all(a["state"] == "ready" for a in snap["accounts"]):
            cli.wait_change(revision)
            revision = cli.changes
            snap = cli.request("snapshot")
        assert cli.request("avatar", **route) == {}
        body = "Test IPC " + uuid4().hex
        cli.request("foreground", active=True)
        cli.request("typing", **route, active=True)
        cli.request("typing", **route, active=False)
        original = cli.request("messages", **route)[-1]
        cli.request("send", **route, text=body, replyToID=original["id"])
        revision = cli.changes
        while True:
            snap = cli.request("snapshot")
            if snap["chats"][0].get("typing") == ["Demo"]:
                break
            cli.wait_change(revision)
            revision = cli.changes
        messages = cli.request("messages", **route)
        assert any(m["outgoing"] and m["text"] == body for m in messages)
        # A second provider event arrives after Send has already returned.
        while messages[-1]["outgoing"]:
            cli.wait_change(revision)
            revision = cli.changes
            messages = cli.request("messages", **route)
        assert messages[-1]["sender"] == "Demo"
        while not cli.incoming:
            cli.next()
        assert cli.incoming == [dict(event="incoming", **route, messageID=messages[-1]["id"],
                                     sender="Demo", text=messages[-1]["text"], title="Giulia Rossi")]
        assert cli.request("messages", **route, messageID=original["id"]) == messages
        sent = next(m for m in messages if m["outgoing"] and m["text"] == body)
        assert sent["lastSent"] and sent["lastReadAt"] > 0
        assert sum("lastSent" in m for m in messages) == 1
        assert sent["replyTo"] == {k: original[k] for k in ("id", "sender", "text")}
        cli.request("edit", **route, messageID=sent["id"], text=body + " · aggiornato")
        updated = cli.request("messages", **route)
        assert len(updated) == len(messages)
        assert updated[-2] == dict(sent, text=body + " · aggiornato", edited=True)
        # Reactions modify one existing message. No new arrival, receipt or sort key.
        target = dict(**route, messageID=original["id"])
        before = cli.request("snapshot")["chats"][0]
        cli.request("react", **target, emoji="❤")
        cli.request("react", **target, emoji="❤️")
        reacted = cli.request("messages", **target)
        assert len(reacted) == len(updated)
        assert reacted[-3] == dict(original, reactions=[dict(emoji="❤️", count=1, mine=True)])
        after = cli.request("snapshot")["chats"][0]
        assert after["messageRevision"] == before["messageRevision"] + 1
        assert all(before[k] == after[k] for k in ("unread", "preview", "time"))
        cli.request("react", **target, emoji="👍🏽")
        messages = cli.request("messages", **route)
        assert messages[-3]["reactions"] == [dict(emoji="👍🏽", count=1, mine=True)]
        assert not cli.request("snapshot")["chats"][0].get("typing")
        cli.request("read", **route, throughID=messages[-1]["id"])
        # Demo accepts reads locally through the same worker as a live adapter.
        while True:
            revision = cli.changes
            chat = cli.request("snapshot")["chats"][0]
            assert chat["unread"] == 0
            if not chat.get("readPending"):
                assert not chat.get("needsReadSync")
                break
            cli.wait_change(revision)
        cli.request("setPinned", **route, active=True)
        cli.request("setMute", **route, mutedUntil=-1)
        chat = cli.request("snapshot")["chats"][0]
        assert chat["pinned"] and chat["mutedUntil"] == -1
        info = cli.request("info")
        assert info["protocol"] == 15
        pid = info["pid"]
        assert len(cli.incoming) == 1
    finally:
        cli.close()

    # With the UI bridge gone, the engine still owns the same profile.
    cli = Client(env)
    try:
        assert cli.request("info")["pid"] == pid
        assert cli.request("messages", **route) == messages
    finally:
        cli.close()
    subprocess.run([BINARY, "stop"], env=env, check=True)
    for _ in range(100):
        if not (directory / "demo/engine.sock").exists():
            break
        time.sleep(0.05)
    cli = Client(env)
    try:
        info = cli.request("info")
        assert info["pid"] != pid
        assert cli.request("messages", **route) == messages
        cli.request("react", **target, emoji="")
        assert cli.request("messages", **route) == updated
        telegram = dict(provider="telegram", chatID="studio")
        other = cli.request("messages", **telegram)[-1]
        cli.request("react", **telegram, messageID=other["id"], emoji="🔥")
        assert cli.request("messages", **telegram)[-1]["reactions"] == [dict(emoji="🔥", count=1, mine=True)]
        chat = cli.request("snapshot")["chats"][0]
        assert chat["unread"] == 0 and chat["pinned"] and chat["mutedUntil"] == -1
        cli.request("setMute", **route, mutedUntil=0)
        cli.request("setPinned", **route, active=False)
        chat = cli.request("snapshot")["chats"][0]
        assert not chat.get("pinned") and not chat.get("mutedUntil")
        assert not cli.incoming
        rss = subprocess.check_output(["ps", "-o", "rss=", "-p", str(info["pid"])], text=True)
        # Transfer more than the JSON scanner limit without putting bytes on the socket.
        stage = cli.request("prepareMedia", **route)
        contents = b"Chapp demo " * 20_000
        Path(stage["path"]).write_bytes(contents)
        cli.request("sendMedia", **route, uploadID=stage["uploadID"], fileName="prova.txt",
                    text="Documento 📎", replyToID=original["id"])
        attachment = cli.request("messages", **route)[-1]
        assert attachment["text"] == "Documento 📎" and attachment["replyTo"]["id"] == original["id"]
        assert attachment["media"]["size"] == len(contents) and attachment["media"]["kind"] == "document"
        assert "ref" not in attachment["media"] and not Path(stage["path"]).exists()
        local = cli.request("media", **route, messageID=attachment["id"])
        assert Path(local["path"]).read_bytes() == contents
        print("OK · digitazione, invio, citazione, modifica, reazioni, notifiche, letture, riavvio e allegati con emoji.")
        print(f"Engine demo dopo il riavvio: {int(rss.strip()) / 1024:.1f} MiB RSS.")
    finally:
        cli.close()


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="chapp-", dir="/tmp") as tmp:
        env = dict(os.environ, CHAPP_MODE="demo", CHAPP_DATA_DIR=tmp)
        try:
            smoke(env, Path(tmp))
        finally:
            subprocess.run([BINARY, "stop"], env=env, capture_output=True)

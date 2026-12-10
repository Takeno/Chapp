"""Build chappd with app credentials and tag the IPC pair with the same configuration."""
import hashlib
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys

KEYS = ("TELEGRAM_API_ID", "TELEGRAM_API_HASH")


def credentials(path, env):
    # Treat the pair as a unit: never combine an exported ID with a hash from another app.
    if any(key in env for key in KEYS):
        values = env
    else:
        values = {}
        if path.exists():
            for number, line in enumerate(path.read_text(encoding="utf-8-sig").splitlines(), 1):
                match = re.fullmatch(r"\s*(?:export\s+)?(TELEGRAM_API_ID|TELEGRAM_API_HASH)\s*=\s*(.*)", line)
                if not match:
                    continue
                key, raw = match.groups()
                try:
                    tokens = shlex.split(raw, comments=True)
                except ValueError:
                    raise ValueError(f"{path.name}, riga {number}: controlla le virgolette di {key}") from None
                if len(tokens) > 1 or key in values:
                    raise ValueError(f"{path.name}, riga {number}: assegna un solo valore a {key}")
                values[key] = tokens[0] if tokens else ""
    api_id, api_hash = (values.get(key, "").strip() for key in KEYS)
    if not api_id and not api_hash:
        return None
    if not re.fullmatch(r"[0-9]{1,10}", api_id) or not 0 < int(api_id) <= 2147483647:
        raise ValueError("TELEGRAM_API_ID deve essere un numero intero positivo a 32 bit")
    if not re.fullmatch(r"[0-9a-fA-F]{32}", api_hash):
        raise ValueError("TELEGRAM_API_HASH deve contenere 32 caratteri esadecimali")
    return str(int(api_id)), api_hash.lower()


def build(root, output):
    pair = credentials(root / ".env.local", os.environ)
    common = "-s -w"
    daemon = ""
    if pair:
        api_id, api_hash = pair
        config = hashlib.sha256(f"{api_id}:{api_hash}".encode()).hexdigest()[:16]
        common += f" -X chapp/host/internal/profile.BuildConfig={config}"
        daemon = f" -X chapp/telegram.buildAPIID={api_id} -X chapp/telegram.buildAPIHash={api_hash}"
    else:
        print("Build senza Telegram. Per abilitarlo compila .env.local e ricostruisci l’app.", flush=True)

    for binary, package, flags in (("chappd", ".", common + daemon), ("chapp", "./cmd/chapp", common)):
        result = subprocess.run(
            ["go", "build", "-trimpath", "-ldflags", flags, "-o", output / binary, package],
            cwd=root / "engine/host",
        )
        # Avoid exposing the full linker command in a CalledProcessError traceback.
        if result.returncode:
            raise SystemExit(result.returncode)


if __name__ == "__main__":
    try:
        build(Path(__file__).resolve().parents[1], Path(sys.argv[1]).resolve())
    except (OSError, ValueError) as error:
        raise SystemExit(f"Build Chapp: {error}") from None

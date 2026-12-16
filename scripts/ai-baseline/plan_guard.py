"""Read-only subscription preflight for isolated evaluations. No model requests."""
import json
import os
import signal
import subprocess
import time
from contextlib import suppress
from decimal import Decimal, InvalidOperation
from pathlib import Path


def snapshot():
    """Return only plan and usage metadata. Never log the account response."""
    proc = subprocess.Popen(
        ["codex", "app-server"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL, text=True, start_new_session=True,
    )

    def read(i, method, params):
        print(json.dumps(dict(jsonrpc="2.0", id=i, method=method, params=params)),
              file=proc.stdin, flush=True)
        for line in proc.stdout:
            reply = json.loads(line)
            if reply.get("id") == i:
                return reply["result"]
        raise EOFError()

    def timeout(*_):
        raise TimeoutError()

    previous = signal.signal(signal.SIGALRM, timeout)
    signal.alarm(10)
    try:
        read(1, "initialize", {"clientInfo": {"name": "mp_evaluation", "version": "1"}})
        account = read(2, "account/read", {"refreshToken": False})["account"]
        usage = read(3, "account/rateLimits/read", {})["rateLimits"]
        return account, usage
    finally:
        signal.alarm(0)
        signal.signal(signal.SIGALRM, previous)
        with suppress(BrokenPipeError):
            proc.stdin.close()
        try:
            proc.wait(timeout=0.5)
        except subprocess.TimeoutExpired:
            os.killpg(proc.pid, signal.SIGKILL)
            proc.wait()
        proc.stdout.close()


def check(reference, reader=snapshot):
    for attempt in range(2):
        try:
            account, usage = reader()
            if account is None or account["type"] != "chatgpt" or account["planType"] != reference["plan"]:
                return "account_changed", None
            if usage.get("rateLimitReachedType") or usage.get("secondary"):
                return "limit_or_window_changed", None
            primary = usage["primary"]
            percent = primary["usedPercent"]
            if type(percent) is not int or not 0 <= percent <= 100:
                raise ValueError()
            if percent >= 25:
                return "weekly_limit", percent
            if primary["windowDurationMins"] != 10080 or abs(primary["resetsAt"] - reference["reset"]) > 15:
                return "window_changed", percent
            if Decimal(usage["credits"]["balance"]) != Decimal(reference["balance"]):
                return "credits_changed", percent
            return "ok" if not attempt else "rechecked", percent
        except (KeyError, AttributeError, TypeError, ValueError, EOFError, OSError, InvalidOperation):
            if attempt:
                return "usage_unknown", None


def main():
    # A fresh directory belongs to a single serial run. Preserve terminal stops.
    root = Path(os.environ["MP_PLAN_RUN"])
    stop = root / "stop"
    if stop.exists():
        return 1
    reason, percent = check(json.loads((root / "reference.json").read_text()))
    allowed = reason in ("ok", "rechecked")
    if not allowed:
        stop.touch()
    with (root / "checks.jsonl").open("a") as log:
        print(json.dumps([int(time.time()), percent, reason]), file=log)
    return 0 if allowed and not stop.exists() else 1


if __name__ == "__main__":
    raise SystemExit(main())

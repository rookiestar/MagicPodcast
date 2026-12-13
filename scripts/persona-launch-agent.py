"""Print a macOS LaunchAgent definition for one local transcript index generation."""

import argparse
import plistlib
import re
import sys
from pathlib import Path


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    for name in ("python", "source", "model", "root"):
        cli.add_argument("--" + name, type=Path, required=True)
    cli.add_argument("--reranker", type=Path)
    cli.add_argument("--shortlist-reranker", type=Path)
    cli.add_argument("--dictionary", type=Path)
    cli.add_argument("--generation", default="v1")
    cli.add_argument(
        "--worker",
        type=Path,
        default=Path(__file__).resolve().parents[1]
        / "backend"
        / "scripts"
        / "persona_semantics.py",
    )
    options = cli.parse_args()
    if not re.fullmatch(r"[a-zA-Z0-9_-]{1,32}", options.generation):
        cli.error(
            "generation must be a short name suitable for the socket and launchd label"
        )
    for path in (
        options.python,
        options.source,
        options.worker,
        options.model / "model.safetensors",
    ):
        if not path.is_file():
            cli.error(f"required file is missing: {path}")
    if options.reranker and not (options.reranker / "model.safetensors").is_file():
        cli.error("reranker directory does not contain model.safetensors")
    if options.shortlist_reranker and (
        not options.reranker
        or not (options.shortlist_reranker / "model.safetensors").is_file()
    ):
        cli.error(
            "shortlist reranker requires the base reranker and its pinned local weights"
        )
    if options.dictionary and not options.dictionary.is_file():
        cli.error("dictionary archive is missing")
    root = options.root.resolve()
    socket = root / (options.generation + ".sock")
    if len(bytes(socket)) >= 104:
        cli.error("generation socket path exceeds the macOS Unix socket limit")
    args = [
        str(options.python.absolute()),
        str(options.worker.resolve()),
        "serve",
        "--source",
        str(options.source.resolve()),
        "--model",
        str(options.model.resolve()),
        "--index",
        str(root / "vectors.sqlite"),
        "--socket",
        str(socket),
    ]
    if options.reranker:
        args.extend(["--reranker", str(options.reranker.resolve())])
    if options.shortlist_reranker:
        args.extend(["--shortlist-reranker", str(options.shortlist_reranker.resolve())])
    if options.dictionary:
        args.extend(["--dictionary", str(options.dictionary.resolve())])
    plistlib.dump(
        {
            "Label": "cn.rookiestar.magicpodcast-persona-" + options.generation,
            "ProgramArguments": args,
            "WorkingDirectory": str(root),
            "RunAtLoad": True,
            "KeepAlive": True,
            "ThrottleInterval": 10,
            "ProcessType": "Adaptive",
            "StandardOutPath": str(root / (options.generation + ".out.log")),
            "StandardErrorPath": str(root / (options.generation + ".err.log")),
            "EnvironmentVariables": {
                "PYTHONDONTWRITEBYTECODE": "1",
                "HF_HUB_OFFLINE": "1",
                "TRANSFORMERS_OFFLINE": "1",
            },
        },
        sys.stdout.buffer,
    )


if __name__ == "__main__":
    main()

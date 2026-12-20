#!/usr/bin/env python3
"""Restricted one-execution Codex SDK host for MagicPodcast.

The Go parent owns execution identity and process supervision. This process
owns at most one active SDK client, one thread, and one turn. Stdout is reserved for the
versioned JSONL protocol; diagnostics never include prompts, results, paths, or
credentials.
"""

from __future__ import annotations

import asyncio
import json
import os
import re
import signal
import sys
import time
import urllib.parse
from contextlib import asynccontextmanager, nullcontext
from dataclasses import dataclass, replace
from pathlib import Path
from typing import Any

PROTOCOL_VERSION = 4
EXPECTED_SDK_VERSION = "0.172.0"
EXPECTED_RUNTIME_VERSION = "0.172.0"
MAX_COMMAND_BYTES = 8 << 20
ALLOWED_COMMAND_KEYS = {
    "protocol_version",
    "type",
    "execution_id",
    "kind",
    "working_directory",
    "prompt",
    "output_schema",
    "sandbox",
    "allowed_tools",
    "model_profile",
}
MODEL_PROFILE_KEYS = {"profile_id", "model", "effort", "service_tier"}
SAFE_ITEM_TYPES = {
    "agentMessage",
    "contextCompaction",
    "enteredReviewMode",
    "exitedReviewMode",
    "hookPrompt",
    "plan",
    "reasoning",
    "sleep",
    "userMessage",
}
TOOL_ITEM_CAPABILITIES = {
    "webSearch": "web_search",
}
DENIED_CAPABILITY_NAMES = {
    "collabAgentToolCall": "subagent",
    "commandExecution": "shell",
    "dynamicToolCall": "external_tool",
    "fileChange": "file_write",
    "imageGeneration": "image_generation",
    "imageView": "image_read",
    "mcpToolCall": "external_tool",
    "subAgentActivity": "subagent",
    "webSearch": "web_search",
}
DISABLED_RUNTIME_FEATURES = (
    "apps",
    "browser_use",
    "browser_use_external",
    "browser_use_full_cdp_access",
    "chronicle",
    "code_mode",
    "code_mode_host",
    "computer_use",
    "enable_mcp_apps",
    "executor_capability_discovery",
    "exec_permission_approvals",
    "hooks",
    "image_generation",
    "in_app_browser",
    "memories",
    "multi_agent",
    "multi_agent_v2",
    "plugins",
    "plugin_sharing",
    "recommended_plugins",
    "remote_plugin",
    "request_permissions_tool",
    "shell_snapshot",
    "shell_tool",
    "skill_mcp_dependency_install",
    "skill_search",
    "standalone_web_search",
    "tool_suggest",
    "unified_exec",
    "view_image",
)

# Structured progress bounds. They mirror the module-side protocol limits so
# sanitized host output never trips the parent's fail-closed validation.
MAX_PROGRESS_FRAMES = 256
MAX_PROGRESS_TEXT_RUNES = 200
MAX_PROGRESS_METADATA_ENTRIES = 8
MAX_PROGRESS_METADATA_RUNES = 200
MAX_ACTIVITY_UPDATES = 16
REASONING_UPDATE_EVERY = 4
MAX_CANDIDATE_DOMAINS = 8
ITEM_CATEGORIES = {
    "webSearch": "web_search",
    "reasoning": "reasoning",
    "plan": "plan",
    "agentMessage": "agent_message",
}


class ActivityTracker:
    """Maps stable SDK notifications to sanitized neutral activity frames.

    Activities are identified by provider-neutral IDs and a continuous
    ordinal. Display text is bounded plain text with managed paths redacted;
    candidate sources only ever expose public domains. Raw prompts, reasoning
    content, provider payloads, and identities never reach progress frames.
    """

    def __init__(self, emitter: Emitter, request: Request) -> None:
        self.emitter = emitter
        self.redact_paths = [
            path
            for path in (
                request.working_directory,
                os.environ.get("MAGICPODCAST_CODEX_RUNTIME_HOME", ""),
            )
            if path
        ]
        self.counter = 0
        self.frames = 0
        self.activities: dict[str, dict[str, Any]] = {}

    def sanitize_display_text(self, value: Any, limit: int) -> str:
        if not isinstance(value, str):
            return ""
        text = value.replace("\x00", " ")
        for path in self.redact_paths:
            if path in text:
                text = text.replace(path, "[已脱敏路径]")
        text = " ".join(text.split())
        text = "".join(
            character for character in text if character.isprintable()
        )
        if len(text) > limit:
            text = text[: limit - 1] + "…"
        return text

    def sanitize_metadata(
        self,
        metadata: dict[str, Any] | None,
    ) -> dict[str, str] | None:
        if not metadata:
            return None
        sanitized: dict[str, str] = {}
        for key, value in metadata.items():
            clean_key = self.sanitize_display_text(key, 64)
            clean_value = self.sanitize_display_text(
                value,
                MAX_PROGRESS_METADATA_RUNES,
            )
            if clean_key and clean_value:
                sanitized[clean_key] = clean_value
            if len(sanitized) >= MAX_PROGRESS_METADATA_ENTRIES:
                break
        return sanitized or None

    def register(self, key: str, category: str) -> dict[str, Any] | None:
        record = self.activities.get(key)
        if record is not None:
            return record
        self.counter += 1
        record = {
            "id": f"a{self.counter}",
            "ordinal": self.counter,
            "category": category,
            "state": "",
            "updates": 0,
            "deltas": 0,
            "text": "",
            "started_at": time.monotonic(),
        }
        self.activities[key] = record
        return record

    def elapsed_ms(self, record: dict[str, Any]) -> int:
        return max(
            0,
            int((time.monotonic() - record["started_at"]) * 1000),
        )

    def emit(
        self,
        record: dict[str, Any],
        state: str,
        display_text: str,
        metadata: dict[str, str] | None = None,
    ) -> None:
        if self.frames >= MAX_PROGRESS_FRAMES:
            return
        progress: dict[str, Any] = {
            "activity_id": record["id"],
            "ordinal": record["ordinal"],
            "category": record["category"],
            "state": state,
        }
        clean_text = self.sanitize_display_text(
            display_text,
            MAX_PROGRESS_TEXT_RUNES,
        )
        if clean_text:
            progress["display_text"] = clean_text
        clean_metadata = self.sanitize_metadata(metadata)
        if clean_metadata:
            progress["metadata"] = clean_metadata
        elapsed = self.elapsed_ms(record)
        if elapsed > 0 and state != "started":
            progress["elapsed_ms"] = elapsed
        self.frames += 1
        self.emitter.emit("progress", progress=progress)

    def ensure_started(
        self,
        key: str,
        category: str,
        display_text: str = "",
    ) -> dict[str, Any] | None:
        record = self.register(key, category)
        if record is None or record["state"]:
            return record
        record["state"] = "started"
        self.emit(record, "started", display_text)
        return record

    def turn_started(self) -> None:
        self.ensure_started("turn", "turn", "执行已开始")

    def connection_error(self, payload: Any) -> None:
        """Map one structured SDK error notification to a connection frame.

        Only provider-confirmed facts cross the boundary: whether the SDK will
        retry, its structured error class, and an optional HTTP status. SDK
        message text, stack details, and payloads never reach progress frames.
        Errors observed after a non-recoverable failure are dropped; the
        terminal notification follows immediately anyway.
        """
        will_retry = bool(getattr(payload, "will_retry", False))
        record = self.activities.get("connection")
        if record is not None and record["state"] in (
            "completed",
            "failed",
        ):
            return
        metadata = {"will_retry": "true" if will_retry else "false"}
        error_class, http_status = connection_error_facts(payload)
        if error_class:
            metadata["error_class"] = error_class
        if http_status:
            metadata["http_status"] = http_status
        if record is None or not record["state"]:
            record = self.register("connection", "connection")
            if record is None:
                return
            record["state"] = "started"
            self.emit(
                record,
                "started",
                "上游连接暂时中断，正在重连" if will_retry else "上游连接失败",
                metadata,
            )
            if will_retry:
                return
        if will_retry:
            if record["updates"] >= MAX_ACTIVITY_UPDATES:
                return
            record["updates"] += 1
            self.emit(record, "updated", "上游连接暂时中断，正在重连", metadata)
        else:
            record["state"] = "failed"
            self.emit(record, "failed", "上游连接失败", metadata)

    @staticmethod
    def item_key(item: Any) -> str:
        root = getattr(item, "root", item)
        item_id = str(getattr(root, "id", "") or "")
        if not item_id:
            item_id = str(getattr(root, "type", "") or "item")
        return f"item:{item_id}"

    @staticmethod
    def item_category(item: Any) -> str:
        root = getattr(item, "root", item)
        item_type = value_of(getattr(root, "type", ""))
        return ITEM_CATEGORIES.get(item_type, "item")

    def item_started(self, item: Any) -> None:
        key = self.item_key(item)
        display = ""
        if self.item_category(item) == "web_search":
            root = getattr(item, "root", item)
            display = self.sanitize_display_text(
                getattr(root, "query", ""),
                MAX_PROGRESS_TEXT_RUNES,
            )
        self.ensure_started(key, self.item_category(item), display)

    def reasoning_delta(self, payload: Any) -> None:
        delta = getattr(payload, "delta", None)
        if not isinstance(delta, str) or not delta:
            return
        key = "item:" + value_of(getattr(payload, "item_id", ""))
        record = self.ensure_started(key, "reasoning")
        if record is None or record["state"] != "started":
            return
        record["text"] = (record["text"] + delta)[
            -MAX_PROGRESS_TEXT_RUNES:
        ]
        record["deltas"] += 1
        if (
            record["deltas"] % REASONING_UPDATE_EVERY == 0
            and record["updates"] < MAX_ACTIVITY_UPDATES
        ):
            record["updates"] += 1
            self.emit(record, "updated", record["text"])

    def plan_delta(self, payload: Any) -> None:
        delta = getattr(payload, "delta", None)
        if not isinstance(delta, str) or not delta:
            return
        key = "item:" + value_of(getattr(payload, "item_id", ""))
        record = self.ensure_started(key, "plan")
        if record is None or record["state"] != "started":
            return
        record["text"] = (record["text"] + delta)[
            -MAX_PROGRESS_TEXT_RUNES:
        ]
        record["deltas"] += 1
        if (
            record["deltas"] % REASONING_UPDATE_EVERY == 0
            and record["updates"] < MAX_ACTIVITY_UPDATES
        ):
            record["updates"] += 1
            self.emit(record, "updated", record["text"])

    @staticmethod
    def web_search_metadata(item: Any) -> dict[str, str] | None:
        root = getattr(item, "root", item)
        results = getattr(root, "results", None)
        if not isinstance(results, list):
            return None
        domains: list[str] = []
        for entry in results:
            if not isinstance(entry, dict):
                continue
            url = entry.get("url") or entry.get("href") or ""
            domain = sanitize_domain(url) if isinstance(url, str) else ""
            if domain and domain not in domains:
                domains.append(domain)
            if len(domains) >= MAX_CANDIDATE_DOMAINS:
                break
        metadata: dict[str, str] = {
            "candidate_count": str(len(results)),
        }
        if domains:
            metadata["candidate_domains"] = " ".join(domains)
        return metadata

    def item_completed(self, item: Any) -> None:
        key = self.item_key(item)
        record = self.activities.get(key)
        if record is None or record["state"] != "started":
            return
        root = getattr(item, "root", item)
        display = record["text"]
        metadata: dict[str, str] | None = None
        if record["category"] == "web_search":
            display = self.sanitize_display_text(
                getattr(root, "query", "") or record["text"],
                MAX_PROGRESS_TEXT_RUNES,
            )
            metadata = self.web_search_metadata(item)
        elif record["category"] == "reasoning":
            summary = getattr(root, "summary", None)
            if isinstance(summary, list):
                display = " ".join(
                    part for part in summary if isinstance(part, str)
                )
        elif record["category"] == "plan":
            plan_text = getattr(root, "text", None)
            if isinstance(plan_text, str) and plan_text:
                display = plan_text
        record["state"] = "completed"
        self.emit(record, "completed", display, metadata)


class HostFailure(Exception):
    def __init__(self, code: str, safe_message: str) -> None:
        super().__init__(safe_message)
        self.code = code
        self.safe_message = safe_message


@dataclass(frozen=True)
class ModelProfile:
    profile_id: str
    model: str
    effort: str
    service_tier: str


@dataclass(frozen=True)
class Request:
    execution_id: str
    kind: str
    working_directory: str
    prompt: str
    output_schema: dict[str, Any] | None
    sandbox: str
    allowed_tools: frozenset[str]
    model_profile: ModelProfile | None = None


@dataclass(frozen=True)
class Outcome:
    status: str
    result: dict[str, Any] | None = None
    error_code: str = ""
    safe_message: str = ""


class Emitter:
    def __init__(self, execution_id: str) -> None:
        self.execution_id = execution_id
        self.sequence = 0
        self.ready = False

    def emit(self, event_type: str, **fields: Any) -> None:
        self.sequence += 1
        frame = {
            "protocol_version": PROTOCOL_VERSION,
            "execution_id": self.execution_id,
            "sequence": self.sequence,
            "type": event_type,
            **fields,
        }
        payload = json.dumps(
            frame,
            ensure_ascii=False,
            separators=(",", ":"),
        )
        sys.stdout.write(payload + "\n")
        sys.stdout.flush()
        if event_type == "ready":
            self.ready = True


class CancelState:
    def __init__(self) -> None:
        self.event = asyncio.Event()
        self.protocol_error = False

    def request(self, *, protocol_error: bool = False) -> None:
        self.protocol_error = self.protocol_error or protocol_error
        self.event.set()


async def connect_stdin() -> asyncio.StreamReader:
    loop = asyncio.get_running_loop()
    reader = asyncio.StreamReader(limit=MAX_COMMAND_BYTES)
    protocol = asyncio.StreamReaderProtocol(reader)
    await loop.connect_read_pipe(lambda: protocol, sys.stdin.buffer)
    return reader


async def read_command(reader: asyncio.StreamReader) -> dict[str, Any] | None:
    try:
        line = await reader.readline()
    except (ValueError, asyncio.LimitOverrunError) as exc:
        raise HostFailure(
            "runtime_protocol_error",
            "runtime command exceeded protocol limits",
        ) from exc
    if line == b"":
        return None
    if len(line) > MAX_COMMAND_BYTES:
        raise HostFailure(
            "runtime_protocol_error",
            "runtime command exceeded protocol limits",
        )
    try:
        value = json.loads(line)
    except json.JSONDecodeError as exc:
        raise HostFailure(
            "runtime_protocol_error",
            "runtime command was not valid JSON",
        ) from exc
    if not isinstance(value, dict):
        raise HostFailure(
            "runtime_protocol_error",
            "runtime command must be a JSON object",
        )
    return value


def safe_profile_token(value: Any) -> bool:
    return (
        isinstance(value, str)
        and bool(value)
        and not any(
            character <= " " or character >= "\x7f" for character in value
        )
    )


def validate_model_profile(value: Any) -> ModelProfile:
    if not isinstance(value, dict) or set(value) != MODEL_PROFILE_KEYS:
        raise HostFailure(
            "runtime_protocol_error",
            "runtime model profile is invalid",
        )
    profile_id = value["profile_id"]
    model = value["model"]
    effort = value["effort"]
    service_tier = value["service_tier"]
    if not (
        safe_profile_token(profile_id)
        and safe_profile_token(model)
        and safe_profile_token(effort)
    ) or (service_tier != "" and not safe_profile_token(service_tier)):
        raise HostFailure(
            "runtime_protocol_error",
            "runtime model profile is invalid",
        )
    return ModelProfile(
        profile_id=profile_id,
        model=model,
        effort=effort,
        service_tier=service_tier,
    )


def validate_execute(command: dict[str, Any], *, preparing: bool = False) -> Request:
    if set(command) - ALLOWED_COMMAND_KEYS:
        raise HostFailure(
            "runtime_protocol_error",
            "runtime execute command contains unknown fields",
        )
    if command.get("protocol_version") != PROTOCOL_VERSION:
        raise HostFailure(
            "runtime_protocol_error",
            "runtime protocol version is not supported",
        )
    if command.get("type") != ("prepare" if preparing else "execute"):
        raise HostFailure(
            "runtime_protocol_error",
            "runtime first command must create an execution",
        )
    model_profile = command.get("model_profile")
    if model_profile is not None:
        model_profile = validate_model_profile(model_profile)
    execution_id = command.get("execution_id")
    kind = command.get("kind")
    working_directory = command.get("working_directory")
    prompt = command.get("prompt")
    sandbox = command.get("sandbox")
    output_schema = command.get("output_schema")
    allowed_tools = command.get("allowed_tools")
    if not isinstance(execution_id, str) or not execution_id:
        raise HostFailure(
            "runtime_protocol_error",
            "runtime execution identity is missing",
        )
    if kind not in {"episode_notes", "assistant", "smoke"}:
        raise HostFailure(
            "invalid_request",
            "runtime execution kind is not allowed",
        )
    if not isinstance(working_directory, str):
        raise HostFailure(
            "invalid_request",
            "runtime working directory is invalid",
        )
    path = Path(working_directory)
    try:
        resolved = path.resolve(strict=True)
    except OSError as exc:
        raise HostFailure(
            "runtime_unavailable",
            "runtime working directory is unavailable",
        ) from exc
    if not path.is_absolute() or not resolved.is_dir():
        raise HostFailure(
            "invalid_request",
            "runtime working directory is invalid",
        )
    if preparing:
        if (kind != "assistant" or sandbox != "read_only" or allowed_tools != []
                or model_profile is None or prompt != "" or output_schema is not None):
            raise HostFailure("invalid_request", "invalid assistant preparation")
    elif not isinstance(prompt, str) or not prompt.strip():
        raise HostFailure(
            "invalid_request",
            "runtime prompt is invalid",
        )
    if output_schema is not None and not isinstance(output_schema, dict):
        raise HostFailure(
            "invalid_request",
            "runtime output schema is invalid",
        )
    if kind != "assistant" and output_schema is None:
        raise HostFailure(
            "invalid_request",
            "runtime output schema is required",
        )
    if sandbox not in {"read_only", "workspace_write"}:
        raise HostFailure(
            "capability_denied",
            "runtime sandbox is not allowed",
        )
    if not isinstance(allowed_tools, list) or any(
        tool not in {"web_search"} for tool in allowed_tools
    ):
        raise HostFailure(
            "capability_denied",
            "runtime tool capability is not allowed",
        )
    if len(set(allowed_tools)) != len(allowed_tools):
        raise HostFailure(
            "invalid_request",
            "runtime tool capability is duplicated",
        )
    return Request(
        execution_id=execution_id,
        kind=kind,
        working_directory=str(resolved),
        prompt=prompt,
        output_schema=output_schema,
        sandbox=sandbox,
        allowed_tools=frozenset(allowed_tools),
        model_profile=model_profile,
    )


def validate_activation(prepared: Request, command: dict[str, Any] | None) -> Request:
    # A preparation may accept only one validated turn in the same isolated
    # directory. Compare all fields, including future capability additions.
    if command is None:
        raise HostFailure("runtime_protocol_error", "missing execute command")
    actual = validate_execute(command)
    if replace(actual, prompt="", output_schema=None) != prepared:
        raise HostFailure("runtime_protocol_error", "assistant preparation mismatch")
    return actual


async def watch_commands(
    reader: asyncio.StreamReader,
    request: Request,
    cancel_state: CancelState,
) -> None:
    while True:
        try:
            command = await read_command(reader)
        except HostFailure:
            cancel_state.request(protocol_error=True)
            return
        if command is None:
            cancel_state.request()
            return
        if (
            set(command)
            != {"protocol_version", "type", "execution_id"}
            or command.get("protocol_version") != PROTOCOL_VERSION
            or command.get("type") != "cancel"
            or command.get("execution_id") != request.execution_id
        ):
            cancel_state.request(protocol_error=True)
            return
        cancel_state.request()


def source_auth_file() -> Path:
    configured_home = os.environ.get("CODEX_HOME")
    source_home = (
        Path(configured_home).expanduser()
        if configured_home
        else Path.home() / ".codex"
    )
    try:
        auth_file = (source_home / "auth.json").resolve(strict=True)
    except OSError as exc:
        raise HostFailure(
            "authentication_failed",
            "runtime authentication is unavailable",
        ) from exc
    if not auth_file.is_file():
        raise HostFailure(
            "authentication_failed",
            "runtime authentication is unavailable",
        )
    return auth_file


def validate_profile_support(
    model_profile: ModelProfile,
    model_catalog: Any,
) -> None:
    """Fail closed when the account catalog lacks the requested profile.

    The model, the reasoning effort, and an explicitly requested Fast tier
    must all be supported by the current account. There is no nearest-match
    substitution: any unsupported combination is a stable profile error.
    """
    models = getattr(model_catalog, "data", None)
    if not isinstance(models, list):
        raise HostFailure(
            "runtime_unavailable",
            "runtime model profile support could not be verified",
        )
    for model in models:
        if value_of(getattr(model, "model", "")) != model_profile.model and (
            value_of(getattr(model, "id", "")) != model_profile.model
        ):
            continue
        supported_efforts = {
            value_of(getattr(option, "reasoning_effort", ""))
            for option in (
                getattr(model, "supported_reasoning_efforts", None) or []
            )
        }
        if model_profile.effort not in supported_efforts:
            break
        if model_profile.service_tier != "":
            supported_tiers = {
                value_of(getattr(tier, "id", ""))
                for tier in (getattr(model, "service_tiers", None) or [])
            }
            if model_profile.service_tier not in supported_tiers:
                break
        else:
            default_service_tier = getattr(
                model,
                "default_service_tier",
                None,
            )
            if default_service_tier is not None and value_of(
                default_service_tier
            ) not in {"", "default"}:
                break
        return
    raise HostFailure(
        "profile_unavailable",
        "runtime model profile is unavailable on the current account",
    )


def safe_runtime_environment(isolated_home: Path) -> dict[str, str]:
    allowed = {
        "LANG",
        "LC_ALL",
        "PATH",
        "SSL_CERT_DIR",
        "SSL_CERT_FILE",
        "TMPDIR",
    }
    environment = {
        name: os.environ[name]
        for name in allowed
        if name in os.environ
    }
    environment["CODEX_HOME"] = str(isolated_home)
    environment["HOME"] = str(isolated_home)
    environment["XDG_CONFIG_HOME"] = str(isolated_home / "config")
    proxy = os.environ.get("MAGICPODCAST_CODEX_HTTPS_PROXY")
    if proxy:
        environment["https_proxy"] = proxy
    return environment


def parent_owned_runtime_home() -> Path:
    configured_home = os.environ.get(
        "MAGICPODCAST_CODEX_RUNTIME_HOME",
        "",
    )
    isolated_home = Path(configured_home)
    if (
        not configured_home
        or not isolated_home.is_absolute()
        or not isolated_home.is_dir()
    ):
        raise HostFailure(
            "runtime_unavailable",
            "runtime isolation directory is unavailable",
        )
    return isolated_home


def codex_config_overrides(request: Request) -> tuple[str, ...]:
    web_search = (
        "live"
        if "web_search" in request.allowed_tools
        else "disabled"
    )
    # The pinned SDK routes web tools through the code-mode host. Enable that
    # bridge only for a web-enabled request; shell, files, apps, MCP and plugins
    # remain disabled by the execution policy and feature overrides below.
    return (
        'cli_auth_credentials_store="file"',
        f'web_search="{web_search}"',
        *(
            f"features.{feature}={'true' if feature == 'code_mode_host' and web_search == 'live' else 'false'}"
            for feature in DISABLED_RUNTIME_FEATURES
        ),
    )


def value_of(value: Any) -> str:
    return str(getattr(value, "value", value))


def sanitize_domain(url: str) -> str:
    """Return the bare public hostname of an http(s) URL, or "".

    Credentials, ports, paths, query strings, and fragments are never part of
    the result, so candidate activities can only expose public domains.
    """
    try:
        parts = urllib.parse.urlsplit(url)
        hostname = parts.hostname
    except ValueError:
        return ""
    if parts.scheme not in {"http", "https"}:
        return ""
    if not hostname or hostname == "localhost":
        return ""
    if "@" in (parts.netloc or ""):
        return ""
    if "." not in hostname:
        return ""
    return hostname


def turn_model_overrides(
    model_profile: ModelProfile | None,
    reasoning_effort: Any,
) -> dict[str, Any]:
    """Build per-turn model overrides for the fixed SDK.

    The standard tier is expressed by not setting a service tier at all; the
    Fast tier is only ever requested explicitly.
    """
    if model_profile is None:
        return {}
    return {
        "model": model_profile.model,
        "effort": reasoning_effort(model_profile.effort),
        "service_tier": model_profile.service_tier or None,
    }


def runtime_version(metadata: Any) -> str:
    server_info = getattr(metadata, "serverInfo", None)
    version = getattr(server_info, "version", None)
    if not isinstance(version, str) or not version.strip():
        raise HostFailure(
            "runtime_unavailable",
            "runtime version could not be verified",
        )
    normalized = version.strip()
    match = re.fullmatch(
        r"(?P<version>\d+\.\d+\.\d+)(?:\s+[^\r\n]+)?",
        normalized,
    )
    if (
        match is None
        or match.group("version") != EXPECTED_RUNTIME_VERSION
    ):
        raise HostFailure(
            "runtime_unavailable",
            "runtime version is incompatible",
        )
    return f"sdk/{EXPECTED_SDK_VERSION};runtime/{normalized}"


def ensure_authenticated(account_response: Any) -> None:
    requires_auth = getattr(
        account_response,
        "requires_openai_auth",
        getattr(account_response, "requiresOpenaiAuth", True),
    )
    account = getattr(account_response, "account", None)
    if requires_auth and account is None:
        raise HostFailure(
            "authentication_failed",
            "runtime authentication is unavailable",
        )


def item_type(notification: Any) -> str:
    payload = getattr(notification, "payload", None)
    item = getattr(payload, "item", None)
    if item is None:
        params = getattr(payload, "params", None)
        if isinstance(params, dict):
            item = params.get("item")
    item = getattr(item, "root", item)
    if isinstance(item, dict):
        return value_of(item.get("type", ""))
    return value_of(getattr(item, "type", ""))


def connection_error_facts(payload: Any) -> tuple[str, str]:
    """Extract the structured error class and HTTP status, when present.

    The SDK exposes ``codex_error_info`` either as a string enum (for example
    ``unauthorized``, ``usage_limit_exceeded``) or as a single-field variant
    (for example ``responseStreamDisconnected`` with an HTTP status). Only the
    stable class name and the numeric status are returned.
    """
    error = getattr(payload, "error", None)
    info = getattr(error, "codex_error_info", None)
    root = getattr(info, "root", None)
    if root is None:
        return "", ""
    value = getattr(root, "value", None)
    if isinstance(value, str) and value:
        normalized = re.sub(r"(?<!^)(?=[A-Z])", "_", value).lower()
        known = {"unauthorized", "usage_limit_exceeded", "rate_limit_exceeded", "server_overloaded", "context_window_exceeded", "session_budget_exceeded", "internal_server_error", "other", "bad_request"}
        return (normalized if normalized in known else "unknown"), ""
    name = type(root).__name__
    if name.endswith("CodexErrorInfo"):
        name = name[: -len("CodexErrorInfo")]
    snake = re.sub(r"(?<!^)(?=[A-Z])", "_", name).lower()
    if snake not in {"http_connection_failed", "response_stream_connection_failed", "response_stream_disconnected", "response_too_many_failed_attempts"}:
        return "unknown", ""
    status = ""
    for field in ("http_connection_failed", "response_stream_connection_failed", "response_stream_disconnected", "response_too_many_failed_attempts"):
        nested = getattr(root, field, None)
        code = getattr(nested, "http_status_code", None)
        if isinstance(code, int) and code > 0:
            status = str(code)
            break
    return snake, status


def enforce_tool_policy(notification: Any, request: Request) -> None:
    if getattr(notification, "method", "") != "item/started":
        return
    current_type = item_type(notification)
    if current_type in SAFE_ITEM_TYPES:
        return
    required_capability = TOOL_ITEM_CAPABILITIES.get(current_type)
    if required_capability in request.allowed_tools:
        return
    denied_capability = DENIED_CAPABILITY_NAMES.get(
        current_type,
        "unknown_tool",
    )
    raise HostFailure(
        "capability_denied",
        f"runtime requested forbidden {denied_capability} capability",
    )


def agent_message_text(item: Any) -> tuple[str | None, str | None]:
    item = getattr(item, "root", item)
    if isinstance(item, dict):
        item_type = value_of(item.get("type", ""))
        phase = item.get("phase")
        text = item.get("text")
    else:
        item_type = value_of(getattr(item, "type", ""))
        phase = getattr(item, "phase", None)
        text = getattr(item, "text", None)
    if item_type != "agentMessage" or not isinstance(text, str) or not text:
        return None, None
    return value_of(phase) if phase is not None else None, text


def final_agent_text(
    turn: Any,
    streamed_text: str,
    completed_items: list[Any] | None = None,
) -> str:
    fallback: str | None = None
    sources = []
    if completed_items:
        sources.append(completed_items)
    items = getattr(turn, "items", None)
    if isinstance(items, list):
        sources.append(items)
    for source in sources:
        for item in reversed(source):
            phase, text = agent_message_text(item)
            if text is None:
                continue
            if phase == "final_answer":
                return text
            if fallback is None:
                fallback = text
    return fallback or streamed_text


def completed_outcome(
    turn: Any,
    streamed_text: str,
    request: Request,
    completed_items: list[Any] | None = None,
    last_error: tuple[str, str] = ("", ""),
) -> Outcome:
    status = value_of(getattr(turn, "status", ""))
    if status == "interrupted":
        return Outcome(status="cancelled")
    if status != "completed":
        error_class, http_status = connection_error_facts(turn)
        if not error_class or error_class == "unknown":
            error_class, http_status = last_error
        code = "execution_failed"
        if error_class == "unauthorized" or http_status in {"401", "403"}:
            code = "authentication_failed"
        elif error_class in {"usage_limit_exceeded", "rate_limit_exceeded"} or http_status == "429":
            code = "quota_exceeded"
        elif error_class in {"http_connection_failed", "response_stream_connection_failed", "response_stream_disconnected", "response_too_many_failed_attempts"}:
            code = "upstream_connection_failed"
        return Outcome(status="failed", error_code=code, safe_message="runtime turn failed")
    final_text = final_agent_text(turn, streamed_text, completed_items)
    if request.output_schema is None:
        if not final_text.strip():
            raise HostFailure(
                "runtime_protocol_error",
                "runtime completed without an assistant result",
            )
        return Outcome(status="completed", result={"text": final_text})
    try:
        result = json.loads(final_text)
    except json.JSONDecodeError as exc:
        raise HostFailure(
            "structured_parse_failed" if request.kind == "assistant" else "runtime_protocol_error",
            "runtime did not return the required structured result",
        ) from exc
    if not isinstance(result, dict):
        raise HostFailure(
            "structured_not_object" if request.kind == "assistant" else "runtime_protocol_error",
            "runtime structured result is not an object",
        )
    return Outcome(status="completed", result=result)


async def consume_turn(
    turn_handle: Any,
    request: Request,
    emitter: Emitter,
    sdk_started: asyncio.Event,
    host_ready: asyncio.Event,
) -> Outcome:
    streamed_parts: list[str] = []
    completed_items: list[Any] = []
    tracker = ActivityTracker(emitter, request)
    last_error = ("", "")
    async for notification in turn_handle.stream():
        if not sdk_started.is_set():
            sdk_started.set()
            await host_ready.wait()
        enforce_tool_policy(notification, request)
        method = getattr(notification, "method", "")
        payload = getattr(notification, "payload", None)
        # Stable SDK notifications map onto sanitized neutral progress
        # frames; unknown notifications are never forwarded.
        if method == "turn/started":
            tracker.turn_started()
        elif method == "error":
            last_error = connection_error_facts(payload)
            tracker.connection_error(payload)
        elif method == "item/started":
            item = getattr(payload, "item", None)
            if item is not None:
                tracker.item_started(item)
        elif method == "item/agentMessage/delta":
            delta = getattr(payload, "delta", None)
            if isinstance(delta, str) and delta:
                last_error = ("", "")
                streamed_parts.append(delta)
                emitter.emit("output_delta", text=delta)
        elif method == "item/reasoning/summaryTextDelta":
            tracker.reasoning_delta(payload)
        elif method == "item/plan/delta":
            tracker.plan_delta(payload)
        elif method == "item/completed":
            item = getattr(payload, "item", None)
            if item is not None:
                completed_items.append(item)
                tracker.item_completed(item)
        if method == "turn/completed":
            turn = getattr(payload, "turn", None)
            if turn is None:
                raise HostFailure(
                    "runtime_protocol_error",
                    "runtime terminal notification is invalid",
                )
            return completed_outcome(
                turn,
                "".join(streamed_parts),
                request,
                completed_items,
                last_error,
            )
    raise HostFailure(
        "runtime_protocol_error",
        "runtime stream ended without a terminal result",
    )


async def read_preflight(operation, step):
    # Never expose an SDK exception message, account, or catalog contents.
    try:
        return await operation
    except HostFailure:
        raise
    except Exception as exc:
        raise HostFailure("runtime_unavailable", f"runtime {step} check failed") from exc


@asynccontextmanager
async def checked_client(factory, config, profile):
    # An isolated client can start with an incomplete model catalog. Confirm
    # a negative result once in a fresh client before opening any thread.
    for attempt in range(2):
        async with factory(config) as client:
            version = runtime_version(client.metadata)
            # Both reads use the initialized client. Never open a thread until
            # both checks pass, or leave a pending RPC when the client closes.
            catalog_task = asyncio.create_task(client.models()) if profile is not None else None
            try:
                ensure_authenticated(await read_preflight(client.account(refresh_token=False), "account"))
            except BaseException:
                if catalog_task is not None:
                    catalog_task.cancel()
                    await asyncio.gather(catalog_task, return_exceptions=True)
                raise
            if catalog_task is not None:
                catalog = await read_preflight(catalog_task, "catalog")
                try:
                    validate_profile_support(profile, catalog)
                except HostFailure as exc:
                    if exc.code != "profile_unavailable":
                        raise
                    if attempt == 0:
                        continue
                    # A second cold client can also serve a startup snapshot.
                    # Re-read metadata once on this client, before thread_start.
                    # Never retry a turn, change tier or bypass validation.
                    await asyncio.sleep(1.5)
                    validate_profile_support(profile, await read_preflight(client.models(), "catalog"))
            yield client, version
            return


async def run_sdk(
    request: Request,
    emitter: Emitter,
    cancel_state: CancelState,
    activate=None,
) -> Outcome:
    try:
        import openai_codex
        from openai_codex.types import ReasoningEffort
    except ImportError as exc:
        raise HostFailure(
            "runtime_unavailable",
            "runtime SDK is not installed",
        ) from exc

    if getattr(openai_codex, "__version__", None) != EXPECTED_SDK_VERSION:
        raise HostFailure(
            "runtime_unavailable",
            "runtime SDK version is incompatible",
        )

    sandbox = (
        openai_codex.Sandbox.read_only
        if request.sandbox == "read_only"
        else openai_codex.Sandbox.workspace_write
    )
    developer_instructions = (
        "Operate only inside the supplied working directory. "
        "Do not call a tool unless the execution policy explicitly allows it. "
        "Never inspect credentials, unrelated files, databases, backups, or "
        "other executions. Return only the requested result."
    )

    try:
        auth_file = source_auth_file()
        with nullcontext(parent_owned_runtime_home()) as isolated_home:
            try:
                (isolated_home / "auth.json").symlink_to(auth_file)
            except OSError as exc:
                raise HostFailure(
                    "runtime_unavailable",
                    "runtime authentication could not be isolated",
                ) from exc
            config = openai_codex.CodexConfig(
                config_overrides=codex_config_overrides(request),
                cwd=request.working_directory,
                env=safe_runtime_environment(isolated_home),
                experimental_api=False,
            )
            async with checked_client(
                openai_codex.AsyncCodex, config, request.model_profile,
            ) as (client, verified_runtime_version):
                if activate is not None:
                    request = await activate()
                    if cancel_state.event.is_set():
                        return Outcome(status="cancelled")
                # Use the verified model from the start instead of opening a
                # default-model thread and switching on the first turn.
                thread_options = {}
                if request.kind == "assistant" and not request.allowed_tools and request.model_profile:
                    thread_options["model"] = request.model_profile.model
                thread = await client.thread_start(
                    **thread_options,
                    approval_mode=openai_codex.ApprovalMode.deny_all,
                    cwd=request.working_directory,
                    developer_instructions=developer_instructions,
                    ephemeral=True,
                    sandbox=sandbox,
                )
                turn = await thread.turn(
                    request.prompt,
                    approval_mode=openai_codex.ApprovalMode.deny_all,
                    cwd=request.working_directory,
                    output_schema=request.output_schema,
                    sandbox=sandbox,
                    **turn_model_overrides(
                        request.model_profile,
                        ReasoningEffort,
                    ),
                )
                sdk_started = asyncio.Event()
                host_ready = asyncio.Event()
                stream_task = asyncio.create_task(
                    consume_turn(
                        turn,
                        request,
                        emitter,
                        sdk_started,
                        host_ready,
                    )
                )
                sdk_started_task = asyncio.create_task(sdk_started.wait())
                done, _ = await asyncio.wait(
                    {stream_task, sdk_started_task},
                    return_when=asyncio.FIRST_COMPLETED,
                )
                if stream_task in done and not sdk_started.is_set():
                    sdk_started_task.cancel()
                    await asyncio.gather(
                        sdk_started_task,
                        return_exceptions=True,
                    )
                    return await stream_task
                await sdk_started_task
                emitter.emit(
                    "ready",
                    runtime_version=verified_runtime_version,
                )
                host_ready.set()

                cancel_task = asyncio.create_task(cancel_state.event.wait())
                done, _ = await asyncio.wait(
                    {stream_task, cancel_task},
                    return_when=asyncio.FIRST_COMPLETED,
                )
                if stream_task in done:
                    cancel_task.cancel()
                    await asyncio.gather(
                        cancel_task,
                        return_exceptions=True,
                    )
                    try:
                        return await stream_task
                    except HostFailure:
                        await turn.interrupt()
                        raise

                if cancel_state.protocol_error:
                    await turn.interrupt()
                    await asyncio.gather(
                        stream_task,
                        return_exceptions=True,
                    )
                    raise HostFailure(
                        "runtime_protocol_error",
                        "runtime cancellation command is invalid",
                    )

                try:
                    await turn.interrupt()
                except Exception as exc:
                    diagnostic = str(
                        getattr(exc, "message", "")
                    ).strip()
                    if diagnostic == "no active turn to interrupt":
                        return await stream_task
                    raise HostFailure(
                        "native_interrupt_failed",
                        (
                            "runtime native interrupt failed "
                            f"({type(exc).__name__})"
                        ),
                    ) from exc
                emitter.emit(
                    "cancel_ack",
                    cancellation_method="native_interrupt",
                )
                try:
                    outcome = await stream_task
                except HostFailure:
                    raise
                except Exception:
                    return Outcome(status="cancelled")
                if outcome.status == "completed":
                    return outcome
                return Outcome(status="cancelled")
    except HostFailure:
        raise
    except Exception as exc:
        code = "execution_failed" if emitter.ready else "runtime_unavailable"
        message = (
            "runtime execution failed"
            if emitter.ready
            else "runtime preflight failed"
        )
        raise HostFailure(code, message) from exc


async def serve() -> int:
    reader = await connect_stdin()
    command = await read_command(reader)
    if command is None:
        return 2
    preparing = command.get("type") == "prepare"
    request = validate_execute(command, preparing=preparing)
    emitter = Emitter(request.execution_id)
    cancel_state = CancelState()
    loop = asyncio.get_running_loop()
    for signal_name in (signal.SIGINT, signal.SIGTERM):
        try:
            loop.add_signal_handler(signal_name, cancel_state.request)
        except (NotImplementedError, RuntimeError):
            pass

    command_task = None

    async def activate():
        nonlocal command_task
        emitter.emit("prepared")
        check = validate_activation(request, await read_command(reader))
        command_task = asyncio.create_task(watch_commands(reader, check, cancel_state))
        return check

    if not preparing:
        command_task = asyncio.create_task(watch_commands(reader, request, cancel_state))
    try:
        outcome = await run_sdk(request, emitter, cancel_state, activate if preparing else None)
    except HostFailure as exc:
        outcome = Outcome(
            status="failed",
            error_code=exc.code,
            safe_message=exc.safe_message,
        )
    finally:
        if command_task is not None:
            command_task.cancel()
            await asyncio.gather(command_task, return_exceptions=True)

    if outcome.status == "completed":
        emitter.emit(
            "terminal",
            status="completed",
            result=outcome.result,
        )
    elif outcome.status == "cancelled":
        emitter.emit("terminal", status="cancelled")
    else:
        emitter.emit(
            "terminal",
            status="failed",
            error_code=outcome.error_code or "execution_failed",
            safe_message=outcome.safe_message or "runtime execution failed",
        )
    return 0


def main() -> int:
    try:
        return asyncio.run(serve())
    except HostFailure as exc:
        sys.stderr.write(exc.code + "\n")
        return 2
    except Exception:
        return 2


if __name__ == "__main__":
    raise SystemExit(main())

#!/usr/bin/env python3
"""demo_kit.py - scenario-to-demo engine for the byre docs (stdlib only).

A *scenario* is a JSON file that records one real session: chat bubbles, terminal commands and
terminal output, each stamped with the offset (in seconds, from the start of the session) at which
it really happened. This module turns a scenario into

  * a self-contained replay page (dark terminal + chat columns, typewriter rhythm, play/pause,
    scrubber, bilingual chrome, reduced-motion static state), and
  * an agent-ready shell script that contains only the commands the scenario marks `runnable`.

Every string that reaches the page is embedded as JSON and written into the DOM with textContent,
so a scenario cannot inject markup: the only HTML in the output is this module's own template.

Commands (all deterministic - same input, byte-identical output):

    demo_kit.py --schema                 print the scenario JSON Schema
    demo_kit.py --example                print a minimal, valid scenario
    demo_kit.py --forbidden              print the forbidden-string patterns
    demo_kit.py validate SCENARIO.json
    demo_kit.py build SCENARIO.json -o OUT.html [--json]
    demo_kit.py build-all DIR -o OUTDIR [--no-scripts]
    demo_kit.py verify SCENARIO.json OUT.html [--chromium PATH] [--no-browser]

Exit codes: 0 ok, 1 findings (validation/verification failed), 2 usage or setup error.
"""

from __future__ import annotations

import argparse
import hashlib
import html as html_mod
import json
import math
import os
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

SCHEMA_ID = "byre-demo-scenario/1"
TRACKS = ("chat-user", "chat-agent", "terminal", "note")
KINDS = ("message", "command", "output", "block")
CHAT_TRACKS = ("chat-user", "chat-agent")
LOCALES = ("en", "zh")
SECTIONS = ("setup", "verify", "cleanup")
MODES = ("type", "paste", "report")
NOTE_MODES = ("sticky", "transient")

# ----------------------------------------------------------------------------------------------
# Forbidden strings.
#
# The first block is copied verbatim from scripts/check-agent-surface.py (FORBIDDEN) so the two
# gates cannot drift: a scenario that passes here is safe to publish on the same surfaces. The
# second block is the evaluation-harness vocabulary, which must never appear in a public replay.
# ----------------------------------------------------------------------------------------------
FORBIDDEN = [
    ("private IPv4 10/8", re.compile(r"\b10\.\d{1,3}\.\d{1,3}\.\d{1,3}\b")),
    ("private IPv4 192.168/16", re.compile(r"\b192\.168\.\d{1,3}\.\d{1,3}\b")),
    ("private IPv4 172.16/12", re.compile(r"\b172\.(?:1[6-9]|2\d|3[01])\.\d{1,3}\.\d{1,3}\b")),
    ("internal forge hostname", re.compile(r"git\.xiyuera\.site")),
    ("internal mirror hostname", re.compile(r"mirror\.xiyuera\.site")),
    ("internal cluster ingress", re.compile(r"(?:\.k3s\.xiyuera\.site|\bk3s\.xiyuera\.site)")),
    ("internal :8443 port", re.compile(r":8443\b")),
    ("internal gateway data path", re.compile(r"/opt/data\b")),
    ("internal share mount", re.compile(r"/opt/share\b")),
    ("internal agent bot accounts", re.compile(r"\b(?:hermes-eng|hermes-reviewer|hermes-gateway|xiyuera_hermes)\b")),
    ("personal backup mount", re.compile(r"/mnt/hhd\b")),
    # harness vocabulary
    ("harness user", re.compile(r"\bevaluser\b")),
    ("harness scratch dir", re.compile(r"byre-eval")),
    ("harness runner", re.compile(r"run-cmd")),
    ("harness escalation", re.compile(r"sudo\s+-u\b")),
    ("harness ask channel", re.compile(r"ask-user")),
    ("harness agent runtime", re.compile(r"(?i)\bhermes\b")),
]

# Extra guard for commands that get exported into the copy-paste script. The forbidden list above
# already covers harness paths and private addresses; these are the shapes no agent should be handed
# on a docs page regardless of what the session did.
RUNNABLE_GUARD = [
    ("privilege escalation", re.compile(r"(?<![\w-])sudo(?![\w-])")),
    ("shell eval", re.compile(r"(?<![\w-])eval(?![\w-])")),
    ("pipe to shell", re.compile(r"\|\s*(?:ba|z)?sh\b")),
    ("recursive delete from /", re.compile(r"rm\s+-[a-zA-Z]*r[a-zA-Z]*f?\s+/(?:\s|$)")),
]

# ----------------------------------------------------------------------------------------------
# Playback and chrome defaults. A scenario may override the playback numbers and any chrome string.
# ----------------------------------------------------------------------------------------------
DEFAULT_PLAYBACK = {
    # An idle gap longer than max_gap_ms is compressed to it, so a ten-minute session replays in
    # about a minute and a half. Raise it in a scenario's `playback` block if you want the pauses
    # to breathe; the cost is one max_gap_ms per capped gap.
    "max_gap_ms": 2000,
    "min_gap_ms": 60,       # and a gap shorter than this is stretched to this
    "cps": 90,              # terminal typing speed, characters per second
    "chat_cps": 80,          # chat typing speed
    "out_stagger_ms": 60,   # delay between the lines of one output block
    "settle_ms": 150,       # pause after a step's own animation
    "paste_ms": 1500,       # a pasted prompt appears at once
    "report_ms": 2600,      # a final report appears at once
    "note_ms": 600,
    "block_ms": 170,
    "tail_ms": 1500,        # hold on the final state
}

DEFAULT_UI = {
    "en": {
        "chatHead": "Chat · you & your coding agent",
        "termHead": "Terminal · your machine",
        "you": "You",
        "agent": "Your coding agent",
        "play": "Play",
        "pause": "Pause",
        "skip": "Skip to end",
        "replay": "Replay",
        "promptNote": "full prompt · scroll inside the bubble",
        "reportNote": "full report · scroll inside the bubble",
        "trimTitle": "part of the output elided",
        "noteTitle": "note",
        "captionSubTpl": "Timeline compressed from the real session · {date} {start}–{end} ({tz})",
        "subtitleTpl": "{os} · Docker {docker} · {date}",
    },
    "zh": {
        "chatHead": "对话 · 你与你的编码 agent",
        "termHead": "终端 · 你的机器",
        "you": "你",
        "agent": "你的编码 agent",
        "play": "播放",
        "pause": "暂停",
        "skip": "跳到结尾",
        "replay": "重播",
        "promptNote": "完整 prompt · 气泡内可滚动",
        "reportNote": "完整报告 · 气泡内可滚动",
        "trimTitle": "已省略部分输出",
        "noteTitle": "说明",
        "captionSubTpl": "时间轴按真实会话节奏压缩 · {date} {start}–{end}（{tz}）",
        "subtitleTpl": "{os} · Docker {docker} · {date}",
    },
}

PLAYBACK_KEYS = tuple(DEFAULT_PLAYBACK)
UI_KEYS = tuple(DEFAULT_UI["en"])

# ----------------------------------------------------------------------------------------------
# Schema (JSON Schema 2020-12). demos/schema.json is generated from this dict - the unit test
# asserts the committed file still matches, so the published contract cannot drift from the code.
# ----------------------------------------------------------------------------------------------
SCHEMA = {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "$id": "https://byre.xiyuera.site/demos/schema.json",
    "title": "byre demo scenario",
    "description": "One real recorded session, replayed. Terminal text is verbatim and locale "
                   "independent; chat text carries both locales (or one string used for both).",
    "type": "object",
    "additionalProperties": False,
    "required": ["schema", "id", "version", "title", "caption", "provenance", "clock",
                 "locale_default", "steps"],
    "properties": {
        "schema": {"const": SCHEMA_ID},
        "id": {"type": "string", "pattern": "^[a-z0-9][a-z0-9-]*$"},
        "version": {"type": "integer", "minimum": 1},
        "title": {"$ref": "#/$defs/localized"},
        "subtitle": {"$ref": "#/$defs/localized"},
        "caption": {"$ref": "#/$defs/localized"},
        "pipeline": {"$ref": "#/$defs/localized"},
        "provenance": {
            "type": "object",
            "additionalProperties": False,
            "required": ["source", "date", "environment", "notes"],
            "properties": {
                "source": {"type": "string", "minLength": 1},
                "date": {"type": "string", "pattern": "^\\d{4}-\\d{2}-\\d{2}$"},
                "environment": {
                    "type": "object",
                    "additionalProperties": False,
                    "required": ["os", "arch", "docker_version", "disk_before_mb"],
                    "properties": {
                        "os": {"type": "string", "minLength": 1},
                        "kernel": {"type": "string"},
                        "arch": {"type": "string", "minLength": 1},
                        "docker_version": {"type": "string", "minLength": 1},
                        "disk_before_mb": {"type": "integer", "minimum": 0},
                    },
                },
                "notes": {"type": "string", "minLength": 1},
            },
        },
        "clock": {
            "type": "object",
            "additionalProperties": False,
            "required": ["start"],
            "properties": {
                "start": {"type": "string", "pattern": "^\\d{2}:\\d{2}:\\d{2}$"},
                "tz": {"type": "string"},
            },
        },
        "locale_default": {"enum": list(LOCALES)},
        "playback": {
            "type": "object",
            "additionalProperties": False,
            "properties": {k: {"type": "integer", "minimum": 0} for k in PLAYBACK_KEYS},
        },
        "ui": {
            "type": "object",
            "additionalProperties": False,
            "required": list(LOCALES),
            "properties": {
                loc: {
                    "type": "object",
                    "additionalProperties": False,
                    "properties": {k: {"type": "string"} for k in UI_KEYS},
                }
                for loc in LOCALES
            },
        },
        "script_lang": {"enum": list(LOCALES)},
        "script_header": {"$ref": "#/$defs/localized"},
        "metrics": {"type": "object", "additionalProperties": {"type": ["string", "number", "boolean"]}},
        "assertions": {
            "type": "array",
            "items": {
                "type": "object",
                "additionalProperties": False,
                "required": ["id", "expect"],
                "properties": {
                    "id": {"type": "string", "minLength": 1},
                    "expect": {"type": "string", "minLength": 1},
                    "track": {"enum": list(TRACKS) + ["any"]},
                    "note": {"type": "string"},
                },
            },
        },
        "steps": {"type": "array", "minItems": 1, "items": {"$ref": "#/$defs/step"}},
    },
    "$defs": {
        "localized": {
            "type": "object",
            "additionalProperties": False,
            "required": list(LOCALES),
            "properties": {loc: {"type": "string", "minLength": 1} for loc in LOCALES},
        },
        "step": {
            "type": "object",
            "additionalProperties": False,
            "required": ["t", "track", "kind", "text"],
            "properties": {
                "t": {
                    "description": "offset from the start of the session: seconds, or \"mm:ss\"",
                    "oneOf": [{"type": "number", "minimum": 0}, {"type": "string", "pattern": "^\\d+:[0-5]\\d$"}],
                },
                "track": {"enum": list(TRACKS)},
                "kind": {"enum": list(KINDS)},
                "text": {
                    "description": "terminal steps: one verbatim string (locale independent). "
                                   "chat and note steps: a string used for both locales, or {en, zh}.",
                    "oneOf": [{"type": "string"}, {"$ref": "#/$defs/localized"}],
                },
                "mode": {"enum": list(MODES) + list(NOTE_MODES)},
                "column": {"enum": ["chat", "terminal"]},
                "elided": {"type": "boolean"},
                "highlight": {"type": "array", "items": {"type": "string", "minLength": 1}},
                "pause_ms": {"type": "integer", "minimum": 0, "maximum": 20000},
                "runnable": {"type": "boolean"},
                "section": {"enum": list(SECTIONS)},
                "why": {"$ref": "#/$defs/localized"},
                "expect_exit": {"type": "integer"},
                "canonicalized": {"type": "boolean"},
                "src": {"type": "string"},
            },
        },
    },
}

EXAMPLE = {
    "schema": SCHEMA_ID,
    "id": "minimal-example",
    "version": 1,
    "title": {"en": "byre · minimal example", "zh": "byre · 最小示例"},
    "caption": {"en": "All output is from a real recorded session",
                "zh": "所有输出均为真实运行记录"},
    "provenance": {
        "source": "a recorded session on a throwaway machine",
        "date": "2026-01-01",
        "environment": {"os": "Ubuntu 24.04.5 LTS", "arch": "x86_64",
                        "docker_version": "29.1.3", "disk_before_mb": 925},
        "notes": "Example scenario: the strings below are placeholders, not a real run.",
    },
    "clock": {"start": "10:00:00", "tz": "UTC+8"},
    "locale_default": "zh",
    "assertions": [{"id": "same-host", "expect": "HOSTNAME_MATCH=yes", "track": "terminal"}],
    "steps": [
        {"t": 0, "track": "chat-user", "kind": "message", "mode": "paste",
         "text": {"en": "Please start the demo and prove two connections land on one machine.",
                  "zh": "请启动演示，并证明两次连接落在同一台机器上。"}},
        {"t": 4, "track": "terminal", "kind": "command", "text": "./run.sh up",
         "runnable": True, "section": "setup", "why": {"en": "start the gateway", "zh": "启动网关"}},
        {"t": 9, "track": "terminal", "kind": "output", "text": "  gateway up on :2222"},
        {"t": 12, "track": "terminal", "kind": "command", "text": "./run.sh status"},
        {"t": 13, "track": "terminal", "kind": "output",
         "text": "hostname1=2ffb3e4758ab\nhostname2=2ffb3e4758ab\nHOSTNAME_MATCH=yes",
         "highlight": ["HOSTNAME_MATCH=yes"]},
        {"t": 20, "track": "chat-agent", "kind": "message", "mode": "report",
         "text": {"en": "Both connections landed on the same leased instance.",
                  "zh": "两次连接都落在同一个租约实例上。"}},
    ],
}


# ----------------------------------------------------------------------------------------------
# helpers
# ----------------------------------------------------------------------------------------------
class Setup(Exception):
    """Usage or environment problem - exit code 2."""


def parse_t(value, where):
    """Offset in whole milliseconds, from seconds or \"mm:ss\"."""
    if isinstance(value, bool):
        raise ValueError("%s: t must be a number or \"mm:ss\", not a boolean" % where)
    if isinstance(value, (int, float)):
        if value < 0:
            raise ValueError("%s: t must not be negative" % where)
        return int(round(value * 1000))
    if isinstance(value, str):
        m = re.match(r"^(\d+):([0-5]\d)$", value)
        if not m:
            raise ValueError("%s: t must be seconds or \"mm:ss\", got %r" % (where, value))
        return (int(m.group(1)) * 60 + int(m.group(2))) * 1000
    raise ValueError("%s: t must be a number or \"mm:ss\", got %s" % (where, type(value).__name__))


def clock_to_seconds(value, where):
    m = re.match(r"^(\d{2}):(\d{2}):(\d{2})$", value or "")
    if not m:
        raise ValueError("%s: clock.start must look like HH:MM:SS" % where)
    h, mi, s = (int(x) for x in m.groups())
    if mi > 59 or s > 59:
        raise ValueError("%s: clock.start is not a valid time" % where)
    return h * 3600 + mi * 60 + s


def seconds_to_clock(total):
    total = int(total) % 86400
    return "%02d:%02d:%02d" % (total // 3600, (total % 3600) // 60, total % 60)


def sha256_hex(text):
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def iter_strings(node, path="scenario"):
    """Yield (path, string) for every string anywhere in the scenario."""
    if isinstance(node, str):
        yield path, node
    elif isinstance(node, dict):
        for key in node:
            for item in iter_strings(node[key], "%s.%s" % (path, key)):
                yield item
    elif isinstance(node, list):
        for idx, value in enumerate(node):
            for item in iter_strings(value, "%s[%d]" % (path, idx)):
                yield item


def scan_forbidden(text):
    return [(label, m.group(0)) for label, pat in FORBIDDEN for m in pat.finditer(text)]


# ----------------------------------------------------------------------------------------------
# validation
# ----------------------------------------------------------------------------------------------
def validate(scenario):
    """Return (errors, warnings). Empty errors means the scenario is buildable."""
    errors, warnings = [], []

    def err(msg):
        errors.append(msg)

    if not isinstance(scenario, dict):
        return ["scenario must be a JSON object"], []

    allowed_top = set(SCHEMA["properties"])
    for key in scenario:
        if key not in allowed_top:
            err("unknown top-level key %r" % key)
    for key in SCHEMA["required"]:
        if key not in scenario:
            err("missing required key %r" % key)

    if scenario.get("schema") != SCHEMA_ID:
        err("schema must be %r, got %r" % (SCHEMA_ID, scenario.get("schema")))
    sid = scenario.get("id")
    if not isinstance(sid, str) or not re.match(r"^[a-z0-9][a-z0-9-]*$", sid):
        err("id must match ^[a-z0-9][a-z0-9-]*$, got %r" % (sid,))
    if not isinstance(scenario.get("version"), int) or isinstance(scenario.get("version"), bool) \
            or scenario.get("version", 0) < 1:
        err("version must be an integer >= 1")

    for name in ("title", "caption", "subtitle", "pipeline", "script_header"):
        if name not in scenario:
            continue
        value = scenario[name]
        if not isinstance(value, dict):
            err("%s must be an object with en and zh" % name)
            continue
        extra = set(value) - set(LOCALES)
        if extra:
            err("%s has unknown locale keys: %s" % (name, ", ".join(sorted(extra))))
        for loc in LOCALES:
            if not isinstance(value.get(loc), str) or not value.get(loc):
                err("%s.%s must be a non-empty string" % (name, loc))

    prov = scenario.get("provenance")
    if not isinstance(prov, dict):
        err("provenance must be an object")
    else:
        for key in ("source", "date", "environment", "notes"):
            if key not in prov:
                err("provenance.%s is required" % key)
        for key in ("source", "notes"):
            if key in prov and (not isinstance(prov[key], str) or not prov[key].strip()):
                err("provenance.%s must be a non-empty string" % key)
        if "date" in prov and not (isinstance(prov["date"], str)
                                  and re.match(r"^\d{4}-\d{2}-\d{2}$", prov["date"])):
            err("provenance.date must be YYYY-MM-DD")
        env = prov.get("environment")
        if not isinstance(env, dict):
            err("provenance.environment must be an object")
        else:
            for key in ("os", "arch", "docker_version", "disk_before_mb"):
                if key not in env:
                    err("provenance.environment.%s is required" % key)
            for key in ("os", "arch", "docker_version"):
                if key in env and (not isinstance(env[key], str) or not env[key].strip()):
                    err("provenance.environment.%s must be a non-empty string" % key)
            if "kernel" in env and not isinstance(env["kernel"], str):
                err("provenance.environment.kernel must be a string")
            disk = env.get("disk_before_mb")
            if "disk_before_mb" in env and (not isinstance(disk, int) or isinstance(disk, bool) or disk < 0):
                err("provenance.environment.disk_before_mb must be a non-negative integer")
            extra = set(env) - {"os", "kernel", "arch", "docker_version", "disk_before_mb"}
            if extra:
                err("provenance.environment has unknown keys: %s" % ", ".join(sorted(extra)))
        extra = set(prov) - {"source", "date", "environment", "notes"}
        if extra:
            err("provenance has unknown keys: %s" % ", ".join(sorted(extra)))

    clock = scenario.get("clock")
    if not isinstance(clock, dict):
        err("clock must be an object with a start time")
    else:
        try:
            clock_to_seconds(clock.get("start"), "clock")
        except ValueError as exc:
            err(str(exc))
        if "tz" in clock and not isinstance(clock["tz"], str):
            err("clock.tz must be a string")
        extra = set(clock) - {"start", "tz"}
        if extra:
            err("clock has unknown keys: %s" % ", ".join(sorted(extra)))

    if scenario.get("locale_default") not in LOCALES:
        err("locale_default must be one of %s" % ", ".join(LOCALES))
    if "script_lang" in scenario and scenario["script_lang"] not in LOCALES:
        err("script_lang must be one of %s" % ", ".join(LOCALES))

    playback = scenario.get("playback", {})
    if not isinstance(playback, dict):
        err("playback must be an object")
    else:
        for key, value in playback.items():
            if key not in PLAYBACK_KEYS:
                err("playback has unknown key %r" % key)
            elif not isinstance(value, int) or isinstance(value, bool) or value < 0:
                err("playback.%s must be a non-negative integer" % key)
            elif value > 60000:
                err("playback.%s is unreasonably large (%d ms)" % (key, value))

    ui = scenario.get("ui")
    if ui is not None:
        if not isinstance(ui, dict):
            err("ui must be an object keyed by locale")
        else:
            for loc, table in ui.items():
                if loc not in LOCALES:
                    err("ui has unknown locale %r" % loc)
                    continue
                if not isinstance(table, dict):
                    err("ui.%s must be an object" % loc)
                    continue
                for key, value in table.items():
                    if key not in UI_KEYS:
                        err("ui.%s has unknown key %r" % (loc, key))
                    elif not isinstance(value, str):
                        err("ui.%s.%s must be a string" % (loc, key))

    metrics = scenario.get("metrics")
    if metrics is not None:
        if not isinstance(metrics, dict):
            err("metrics must be an object")
        else:
            for key, value in metrics.items():
                if not isinstance(value, (str, int, float, bool)):
                    err("metrics.%s must be a string, number or boolean" % key)

    assertions = scenario.get("assertions", [])
    if not isinstance(assertions, list):
        err("assertions must be an array")
        assertions = []
    for idx, item in enumerate(assertions):
        where = "assertions[%d]" % idx
        if not isinstance(item, dict):
            err("%s must be an object" % where)
            continue
        for key in ("id", "expect"):
            if not isinstance(item.get(key), str) or not item.get(key):
                err("%s.%s must be a non-empty string" % (where, key))
        track = item.get("track", "any")
        if track not in TRACKS + ("any",):
            err("%s.track must be one of %s or \"any\"" % (where, ", ".join(TRACKS)))
        extra = set(item) - {"id", "expect", "track", "note"}
        if extra:
            err("%s has unknown keys: %s" % (where, ", ".join(sorted(extra))))

    steps = scenario.get("steps")
    if not isinstance(steps, list) or not steps:
        err("steps must be a non-empty array")
        steps = []

    prev_ms = None
    terminal_steps = 0
    terminal_output = 0
    canonicalized = 0
    step_keys = set(SCHEMA["$defs"]["step"]["properties"])
    for idx, step in enumerate(steps):
        where = "steps[%d]" % idx
        if not isinstance(step, dict):
            err("%s must be an object" % where)
            continue
        for key in step:
            if key not in step_keys:
                err("%s has unknown key %r" % (where, key))
        for key in ("t", "track", "kind", "text"):
            if key not in step:
                err("%s is missing %r" % (where, key))
        if "t" in step:
            try:
                ms = parse_t(step["t"], where)
            except ValueError as exc:
                err(str(exc))
                ms = None
            if ms is not None:
                if prev_ms is not None and ms < prev_ms:
                    err("%s.t goes backwards: %s after %s"
                        % (where, _fmt_offset(ms), _fmt_offset(prev_ms)))
                prev_ms = ms
        track = step.get("track")
        kind = step.get("kind")
        if track not in TRACKS:
            err("%s.track must be one of %s" % (where, ", ".join(TRACKS)))
        if kind not in KINDS:
            err("%s.kind must be one of %s" % (where, ", ".join(KINDS)))
        if track in TRACKS and kind in KINDS:
            if track == "terminal" and kind == "message":
                err("%s: terminal track takes command, output or block, not message" % where)
            if track in CHAT_TRACKS and kind != "message":
                err("%s: %s track takes kind \"message\" only" % (where, track))
            if track == "note" and kind != "message":
                err("%s: note track takes kind \"message\" only" % where)

        text = step.get("text")
        if "text" in step:
            if track == "terminal":
                if not isinstance(text, str):
                    err("%s.text must be a verbatim string on the terminal track "
                        "(locale independent), not an object" % where)
                elif not text.strip():
                    err("%s.text must not be empty" % where)
            else:
                if isinstance(text, str):
                    if not text.strip():
                        err("%s.text must not be empty" % where)
                elif isinstance(text, dict):
                    extra = set(text) - set(LOCALES)
                    if extra:
                        err("%s.text has unknown locale keys: %s" % (where, ", ".join(sorted(extra))))
                    for loc in LOCALES:
                        if not isinstance(text.get(loc), str) or not text.get(loc):
                            err("%s.text.%s must be a non-empty string" % (where, loc))
                else:
                    err("%s.text must be a string or {en, zh}" % where)

        mode = step.get("mode")
        if mode is not None:
            if track == "note":
                if mode not in NOTE_MODES:
                    err("%s.mode on a note must be one of %s" % (where, ", ".join(NOTE_MODES)))
            elif track in CHAT_TRACKS:
                if mode not in MODES:
                    err("%s.mode must be one of %s" % (where, ", ".join(MODES)))
            else:
                err("%s.mode is only meaningful on chat and note steps" % where)

        column = step.get("column")
        if column is not None:
            if track != "note":
                err("%s.column is only meaningful on note steps" % where)
            elif column not in ("chat", "terminal"):
                err("%s.column must be \"chat\" or \"terminal\"" % where)

        elided = step.get("elided")
        if elided is not None:
            if not isinstance(elided, bool):
                err("%s.elided must be a boolean" % where)
            elif track != "terminal" or kind not in ("output", "block"):
                err("%s.elided is only meaningful on terminal output and block steps" % where)
            elif kind == "block" and not elided:
                err("%s: a block marks an elision, so elided must be true" % where)

        highlight = step.get("highlight")
        if highlight is not None:
            if track != "terminal" or kind != "output":
                err("%s.highlight is only meaningful on terminal output steps" % where)
            elif not isinstance(highlight, list) or not all(
                    isinstance(x, str) and x for x in highlight):
                err("%s.highlight must be an array of non-empty strings" % where)

        pause = step.get("pause_ms")
        if pause is not None and (not isinstance(pause, int) or isinstance(pause, bool)
                                  or pause < 0 or pause > 20000):
            err("%s.pause_ms must be an integer between 0 and 20000" % where)

        runnable = step.get("runnable")
        if runnable is not None:
            if not isinstance(runnable, bool):
                err("%s.runnable must be a boolean" % where)
            elif runnable and not (track == "terminal" and kind == "command"):
                err("%s.runnable is only meaningful on terminal command steps" % where)

        for key in ("section", "why", "expect_exit"):
            if key not in step:
                continue
            if step.get("runnable") is not True:
                err("%s.%s is only meaningful on a runnable command step" % (where, key))
        if "section" in step and step["section"] not in SECTIONS:
            err("%s.section must be one of %s" % (where, ", ".join(SECTIONS)))
        if "why" in step:
            why = step["why"]
            if not isinstance(why, dict) or set(why) != set(LOCALES) or not all(
                    isinstance(why.get(loc), str) and why.get(loc) for loc in LOCALES):
                err("%s.why must be {en, zh} with non-empty strings" % where)
        if "expect_exit" in step and (not isinstance(step["expect_exit"], int)
                                     or isinstance(step["expect_exit"], bool)):
            err("%s.expect_exit must be an integer" % where)

        canonical = step.get("canonicalized")
        if canonical is not None:
            if not isinstance(canonical, bool):
                err("%s.canonicalized must be a boolean" % where)
            elif canonical and not (track == "terminal" and kind == "command"):
                err("%s.canonicalized is only meaningful on terminal command steps" % where)
            elif canonical:
                canonicalized += 1
        if "src" in step and not isinstance(step["src"], str):
            err("%s.src must be a string" % where)

        if track == "terminal":
            terminal_steps += 1
            if kind == "output":
                terminal_output += 1
        if runnable is True and isinstance(text, str):
            for label, pat in RUNNABLE_GUARD:
                m = pat.search(text)
                if m:
                    err("%s is runnable but would export a %s (%r)" % (where, label, m.group(0)))

    if steps and terminal_steps == 0:
        err("the scenario has no terminal steps: a replay without terminal output is not a demo")
    if steps and terminal_output == 0:
        err("the scenario has no terminal output steps")
    if canonicalized and "canonical" not in str(scenario.get("provenance", {}).get("notes", "")).lower():
        warnings.append("%d command step(s) are marked canonicalized but provenance.notes does not "
                        "explain the normalization" % canonicalized)

    for path, value in iter_strings(scenario):
        for label, found in scan_forbidden(value):
            err("%s: forbidden string %s (%r)" % (path, label, found))

    if not errors:
        for idx, item in enumerate(assertions):
            expect = item.get("expect")
            track = item.get("track", "any")
            if not isinstance(expect, str) or not expect:
                continue
            haystack = _assertion_haystack(scenario, track)
            if expect not in haystack:
                err("assertions[%d] (%s): %r does not appear in the %s track"
                    % (idx, item.get("id"), expect, track))
    return errors, warnings


def _fmt_offset(ms):
    return "%d:%02d" % (ms // 60000, (ms % 60000) // 1000)


def _assertion_haystack(scenario, track):
    parts = []
    for step in scenario.get("steps", []):
        if not isinstance(step, dict):
            continue
        step_track = step.get("track")
        if track != "any" and step_track != track:
            continue
        text = step.get("text")
        if isinstance(text, str):
            parts.append(text)
        elif isinstance(text, dict):
            parts.extend(str(v) for v in text.values())
    return "\n".join(parts)


# ----------------------------------------------------------------------------------------------
# schedule: real offsets -> playback milliseconds (deterministic, integer arithmetic)
# ----------------------------------------------------------------------------------------------
def playback_config(scenario):
    cfg = dict(DEFAULT_PLAYBACK)
    cfg.update(scenario.get("playback") or {})
    return cfg


def schedule(scenario):
    """Return (steps_payload, total_ms). Each payload step carries p (playback start ms),
    d (its own playback duration), rt_ms (real offset) and the compressed gap before it."""
    cfg = playback_config(scenario)
    start_s = clock_to_seconds(scenario["clock"]["start"], "clock")
    payload = []
    cursor = 0          # playback ms at which the previous step ended
    prev_rt = None
    prev_d = 0
    for idx, step in enumerate(scenario["steps"]):
        rt_ms = parse_t(step["t"], "steps[%d]" % idx)
        track, kind = step["track"], step["kind"]
        text = step["text"]
        item = {
            "track": track,
            "kind": kind,
            "rt_ms": rt_ms,
            "clock": seconds_to_clock(start_s + rt_ms // 1000),
            "column": step.get("column", "chat") if track == "note" else None,
            "mode": None,
            "text": None,
            "lines": None,
            "cps": 0,
            "hl": False,
            "elided": bool(step.get("elided", False)),
            "src": step.get("src"),
        }
        if track == "terminal":
            if kind == "command":
                item["text"] = text
                item["cps"] = cfg["cps"]
                type_ms = int(math.ceil(len(text) * 1000.0 / cfg["cps"]))
                dur = type_ms + cfg["settle_ms"]
            elif kind == "output":
                lines = text.split("\n")
                highlights = step.get("highlight") or []
                item["lines"] = [
                    {"t": line, "hl": any(h in line for h in highlights)} for line in lines
                ]
                dur = (len(lines) - 1) * cfg["out_stagger_ms"] + cfg["settle_ms"]
            else:  # block
                item["text"] = text
                dur = cfg["block_ms"]
        else:
            localized = {"en": text, "zh": text} if isinstance(text, str) else dict(text)
            item["text"] = localized
            if track == "note":
                item["mode"] = step.get("mode", "sticky")
                dur = cfg["note_ms"]
            else:
                mode = step.get("mode", "type")
                item["mode"] = mode
                if mode == "type":
                    item["cps"] = cfg["chat_cps"]
                    longest = max(len(localized["en"]), len(localized["zh"]))
                    dur = int(math.ceil(longest * 1000.0 / cfg["chat_cps"])) + cfg["settle_ms"] + 400
                elif mode == "paste":
                    dur = cfg["paste_ms"]
                else:  # report
                    dur = cfg["report_ms"]
        dur += int(step.get("pause_ms", 0))

        if prev_rt is None:
            gap = 0
            real_gap = 0
        else:
            real_gap = rt_ms - prev_rt
            idle = max(0, real_gap - prev_d)
            gap = min(max(idle, cfg["min_gap_ms"]), cfg["max_gap_ms"])
        start = cursor + gap
        item["p"] = start
        item["d"] = dur
        item["gap_ms"] = gap
        item["real_gap_ms"] = real_gap
        payload.append(item)
        cursor = start + dur
        prev_rt = rt_ms
        prev_d = dur

    # a transient note disappears when the next chat message appears
    chat_starts = [s["p"] for s in payload if s["track"] in CHAT_TRACKS]
    for item in payload:
        if item["track"] == "note" and item["mode"] == "transient":
            later = [p for p in chat_starts if p > item["p"]]
            item["pe"] = later[0] if later else None
        else:
            item["pe"] = None

    total = cursor + cfg["tail_ms"]
    return payload, total


def build_data(scenario):
    cfg = playback_config(scenario)
    steps, total = schedule(scenario)
    prov = scenario["provenance"]
    env = prov["environment"]
    start_s = clock_to_seconds(scenario["clock"]["start"], "clock")
    last_rt = steps[-1]["rt_ms"] if steps else 0
    ui = {loc: dict(DEFAULT_UI[loc]) for loc in LOCALES}
    for loc, table in (scenario.get("ui") or {}).items():
        if loc in ui and isinstance(table, dict):
            ui[loc].update({k: v for k, v in table.items() if k in UI_KEYS})

    subtitle = scenario.get("subtitle")
    if subtitle is None:
        subtitle = {loc: ui[loc]["subtitleTpl"].format(
            os=env["os"], docker=env["docker_version"], date=prov["date"]) for loc in LOCALES}
    caption_sub = {loc: ui[loc]["captionSubTpl"].format(
        date=prov["date"], start=scenario["clock"]["start"],
        end=seconds_to_clock(start_s + last_rt // 1000),
        tz=scenario["clock"].get("tz", "UTC")) for loc in LOCALES}

    return {
        "schema": SCHEMA_ID,
        "id": scenario["id"],
        "version": scenario["version"],
        "title": scenario["title"],
        "subtitle": subtitle,
        "caption": scenario["caption"],
        "caption_sub": caption_sub,
        "pipeline": scenario.get("pipeline"),
        "clock": {"start": scenario["clock"]["start"], "start_s": start_s,
                  "tz": scenario["clock"].get("tz", "UTC")},
        "locale_default": scenario["locale_default"],
        "playback": {"out_stagger_ms": cfg["out_stagger_ms"], "max_gap_ms": cfg["max_gap_ms"]},
        "total_ms": total,
        "strings": ui,
        "steps": steps,
    }


def data_json(data):
    """JSON for the data block. <, > and & are escaped so the block can never terminate the
    script element or start a comment, and U+2028/U+2029 are escaped for older parsers."""
    raw = json.dumps(data, ensure_ascii=False, separators=(",", ":"))
    raw = raw.replace("<", "\\u003c").replace(">", "\\u003e").replace("&", "\\u0026")
    raw = raw.replace("\u2028", "\\u2028").replace("\u2029", "\\u2029")
    return raw


# ----------------------------------------------------------------------------------------------
# HTML template. The only substitution is the data block: no scenario text is ever written into
# markup, and the runtime builds every node with createElement + textContent.
# ----------------------------------------------------------------------------------------------
TEMPLATE = r"""<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>byre demo replay</title>
<style>
:root{
  --bg:#14161b; --panel:#1a1d24; --panel2:#14171d; --border:#262a33;
  --text:#d6dae2; --muted:#868d9b; --dim:#5b6270;
  --green:#3fb950; --ps1:#7ee787; --code:#e6edf3; --out:#c6cdd8;
  --userbubble:#2c3546; --agentbubble:#212630; --accent:#6ea8fe;
  --mono:ui-monospace,SFMono-Regular,"SF Mono",Menlo,Consolas,"Liberation Mono","PingFang SC","Microsoft YaHei","Noto Sans CJK SC",monospace;
  --sans:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"PingFang SC","Hiragino Sans GB","Microsoft YaHei","Noto Sans CJK SC","Noto Sans",sans-serif;
}
*{box-sizing:border-box}
html,body{height:100%}
body{margin:0;background:var(--bg);color:var(--text);font-family:var(--sans);overflow:hidden}
.mono{font-family:var(--mono)}
.app{height:100%;max-width:1440px;margin:0 auto;display:flex;flex-direction:column;padding:14px 18px 10px;gap:10px;animation:appin .5s ease .05s}
@keyframes appin{from{transform:translateY(6px)}to{transform:none}}
header.top{display:flex;align-items:center;justify-content:space-between;gap:16px;flex:0 0 auto}
.title{font-size:15px;font-weight:650;letter-spacing:.2px}
.chip{font-size:11.5px;color:var(--muted);margin-top:3px}
.topright{display:flex;align-items:center;gap:12px}
.clockchip{display:flex;align-items:center;gap:7px;background:var(--panel);border:1px solid var(--border);border-radius:8px;padding:5px 10px}
.clockdot{width:7px;height:7px;border-radius:50%;background:var(--green);opacity:.9}
.clock{font-family:var(--mono);font-size:12.5px;color:var(--text);min-width:64px;text-align:center}
.langtoggle{display:flex;border:1px solid var(--border);border-radius:8px;overflow:hidden;background:var(--panel)}
.langbtn{appearance:none;border:0;background:transparent;color:var(--muted);font:500 12px var(--sans);padding:6px 11px;cursor:pointer}
.langbtn.on{background:#2a3140;color:var(--text)}
body.embedded .langtoggle{display:none}
main.cols{flex:1 1 auto;min-height:0;display:grid;grid-template-columns:minmax(300px,2fr) minmax(380px,3fr);gap:14px}
.pane{position:relative;display:flex;flex-direction:column;min-height:0;background:var(--panel);border:1px solid var(--border);border-radius:12px;overflow:hidden}
.panehead{flex:0 0 auto;font-size:11px;letter-spacing:.6px;color:var(--muted);padding:9px 14px;border-bottom:1px solid var(--border);background:var(--panel2)}
.panebody{flex:1 1 auto;min-height:0;overflow-y:auto;overscroll-behavior:contain}
.chatbody{padding:14px 14px 18px;display:flex;flex-direction:column;gap:12px}
.termbody{padding:12px 14px 18px;font-size:12.5px;line-height:1.62;background:#111318}
.pane::after{content:"";position:absolute;left:1px;right:1px;bottom:1px;height:26px;pointer-events:none;border-radius:0 0 12px 12px;opacity:0;transition:opacity .2s ease;background:linear-gradient(to bottom,rgba(17,19,24,0),rgba(17,19,24,.95))}
.pane.hasmore::after{opacity:1}
.pane.chatpane::after{background:linear-gradient(to bottom,rgba(26,29,36,0),rgba(26,29,36,.95))}
.panebody::-webkit-scrollbar{width:9px}
.panebody::-webkit-scrollbar-thumb{background:#2c323d;border-radius:5px}
.panebody::-webkit-scrollbar-track{background:transparent}
.panebody{scrollbar-width:thin;scrollbar-color:#2c323d transparent}
.msg{display:none;flex-direction:column;max-width:94%}
.msg.on{display:flex;animation:fadein .28s ease}
.msg.user{align-self:flex-end;align-items:flex-end}
.msg.agent{align-self:flex-start;align-items:flex-start}
.msg .meta{font-size:10.5px;color:var(--dim);margin:0 4px 4px}
.bubble{padding:9px 12px;font-size:13.5px;line-height:1.62;white-space:pre-wrap;word-break:break-word;border-radius:12px}
.msg.user .bubble{background:var(--userbubble);border-radius:12px 12px 4px 12px}
.msg.agent .bubble{background:var(--agentbubble);border:1px solid var(--border);border-radius:12px 12px 12px 4px}
.msg.paste .bubble{max-height:34vh;overflow-y:auto;font-size:12px;line-height:1.55;color:#cdd3dd;scrollbar-width:thin;scrollbar-color:#3a4150 transparent}
.msg.paste .bubble.scrollable{-webkit-mask-image:linear-gradient(to bottom,#000 calc(100% - 38px),transparent);mask-image:linear-gradient(to bottom,#000 calc(100% - 38px),transparent)}
.msg.paste .bubble::-webkit-scrollbar{width:8px}
.msg.paste .bubble::-webkit-scrollbar-thumb{background:#3a4150;border-radius:4px}
.note{font-size:10.5px;color:var(--dim);margin:5px 4px 0}
.msg.report .bubble{max-width:min(560px,100%);max-height:60vh;overflow-y:auto;scrollbar-width:thin;scrollbar-color:#3a4150 transparent}
.msg.report .bubble.scrollable{-webkit-mask-image:linear-gradient(to bottom,#000 calc(100% - 38px),transparent);mask-image:linear-gradient(to bottom,#000 calc(100% - 38px),transparent)}
.msg.report .bubble::-webkit-scrollbar{width:8px}
.msg.report .bubble::-webkit-scrollbar-thumb{background:#3a4150;border-radius:4px}
.msg.report .bubble strong{color:#fff}
.msg.report .bubble code{font-family:var(--mono);font-size:12px;background:#171b22;border:1px solid var(--border);border-radius:5px;padding:1px 5px;color:#dbe4ee}
.statusline{display:none;align-self:center;font-size:11.5px;color:var(--dim);padding:2px 0;text-align:center}
.statusline.on{display:block;animation:fadein .3s ease}
.ln{display:none;white-space:pre-wrap;word-break:break-word}
.ln.on{display:block;animation:fadein .18s ease}
@keyframes fadein{from{opacity:0}to{opacity:1}}
.ln.cmd{color:var(--code);margin-top:.55em}
.ln.cmd .ps1{color:var(--ps1);user-select:none}
.ln.out{color:var(--out)}
.ln.out.hl{color:var(--green);font-weight:650}
.ln.trim{color:var(--dim);user-select:none}
.ln.noteline{color:var(--dim);font-style:italic}
.typing::after{content:"\25cb";color:var(--ps1);animation:blink 1.05s steps(2,start) infinite;margin-left:1px}
@keyframes blink{to{visibility:hidden}}
.controls{flex:0 0 auto;display:flex;align-items:center;gap:12px;background:var(--panel);border:1px solid var(--border);border-radius:12px;padding:9px 14px}
.ctl{appearance:none;display:inline-flex;align-items:center;justify-content:center;gap:6px;background:#232833;border:1px solid var(--border);color:var(--text);border-radius:8px;height:32px;min-width:36px;padding:0 10px;cursor:pointer;font:500 12px var(--sans)}
.ctl:hover{background:#2a3140}
.ctl svg{width:14px;height:14px;fill:currentColor}
#scrub{flex:1 1 auto;appearance:none;height:4px;border-radius:2px;background:#2c323d;outline:none;cursor:pointer}
#scrub::-webkit-slider-thumb{appearance:none;width:13px;height:13px;border-radius:50%;background:var(--accent);border:0;cursor:pointer}
#scrub::-moz-range-thumb{width:13px;height:13px;border-radius:50%;background:var(--accent);border:0;cursor:pointer}
.tlabel{font-size:11.5px;color:var(--muted);min-width:86px;text-align:right}
footer.foot{flex:0 0 auto;display:flex;flex-direction:column;gap:4px;align-items:center;padding:2px 0 4px}
.caption{font-size:11.5px;color:var(--muted);text-align:center}
.capsep{margin:0 8px;color:var(--dim)}
.pipeline{font-size:11.5px;color:var(--dim);word-break:break-word;text-align:center}
@media (max-width:880px){
  main.cols{grid-template-columns:1fr;grid-template-rows:1fr 1fr}
  .msg.paste .bubble{max-height:26vh}
}
@media (prefers-reduced-motion:reduce){
  *{transition:none!important;animation:none!important}
}
</style>
</head>
<body>
<div class="app" id="app">
  <header class="top">
    <div>
      <div class="title" id="title"></div>
      <div class="chip" id="sub"></div>
    </div>
    <div class="topright">
      <div class="clockchip"><span class="clockdot"></span><span id="clock" class="clock">--:--:--</span></div>
      <div class="langtoggle" id="langtoggle" role="group" aria-label="language">
        <button id="langZh" class="langbtn" type="button">中文</button>
        <button id="langEn" class="langbtn" type="button">EN</button>
      </div>
    </div>
  </header>
  <main class="cols">
    <section class="pane chatpane">
      <div class="panehead" id="chatHead"></div>
      <div class="panebody chatbody" id="chatBody"></div>
    </section>
    <section class="pane">
      <div class="panehead" id="termHead"></div>
      <div class="panebody termbody mono" id="termBody"></div>
    </section>
  </main>
  <div class="controls">
    <button id="btnPlay" class="ctl" type="button"></button>
    <button id="btnSkip" class="ctl" type="button"></button>
    <input id="scrub" type="range" min="0" max="1000" value="0" step="10" aria-label="progress">
    <span id="tlabel" class="tlabel mono">0:00 / 0:00</span>
  </div>
  <footer class="foot">
    <div class="caption"><span id="caption"></span><span class="capsep">·</span><span id="captionSub"></span></div>
    <div class="pipeline mono" id="pipeline"></div>
  </footer>
</div>
<script id="demo-data" type="application/json">__DATA_JSON__</script>
<script>
(function () {
  "use strict";
  var doc = document;
  var D = JSON.parse(doc.getElementById("demo-data").textContent);
  var S = D.strings;
  function byId(id) { return doc.getElementById(id); }
  function el(tag, cls, text) {
    var node = doc.createElement(tag);
    if (cls) { node.className = cls; }
    if (text !== undefined && text !== null) { node.textContent = text; }
    return node;
  }
  function icon(pathData) {
    var ns = "http://www.w3.org/2000/svg";
    var svg = doc.createElementNS(ns, "svg");
    svg.setAttribute("viewBox", "0 0 16 16");
    var p = doc.createElementNS(ns, "path");
    p.setAttribute("d", pathData);
    svg.appendChild(p);
    return svg;
  }
  var ICON_PLAY = "M4 2.5v11l9-5.5-9-5.5z";
  var ICON_PAUSE = "M4 2.5h3v11H4zM9 2.5h3v11H9z";
  var ICON_REPLAY = "M8 3a5 5 0 1 1-4.9 6h1.07A3.9 3.9 0 1 0 8 4.1V6.5L4.5 3.75 8 1v2z";

  var params = new URLSearchParams(window.location.search);
  var embedded = false;
  try { embedded = window.self !== window.parent; } catch (e) { embedded = true; }
  if (embedded) { doc.body.classList.add("embedded"); }

  var lang = (params.get("lang") || D.locale_default || "zh").toLowerCase();
  if (lang !== "en" && lang !== "zh") { lang = D.locale_default; }

  var chatBody = byId("chatBody"), termBody = byId("termBody");
  var chatPane = chatBody.parentNode, termPane = termBody.parentNode;
  var nodes = [];
  var labelled = [];

  function labelledEl(tag, cls, key) {
    var node = el(tag, cls);
    labelled.push({ el: node, key: key });
    return node;
  }

  D.steps.forEach(function (st) {
    if (st.track === "terminal") {
      if (st.kind === "command") {
        var ln = el("div", "ln cmd");
        ln.appendChild(el("span", "ps1", "$ "));
        var ctx = el("span", "ctx", "");
        ln.appendChild(ctx);
        termBody.appendChild(ln);
        nodes.push({ st: st, el: ln, ctx: ctx, typing: true });
      } else if (st.kind === "output") {
        var lines = st.lines.map(function (line) {
          var node = el("div", "ln out" + (line.hl ? " hl" : ""), line.t);
          termBody.appendChild(node);
          return node;
        });
        nodes.push({ st: st, el: lines, lines: true });
      } else {
        var block = el("div", "ln trim", st.text);
        block.title = S[lang].trimTitle;
        termBody.appendChild(block);
        nodes.push({ st: st, el: block, titleKey: "trimTitle" });
      }
      return;
    }
    if (st.track === "note") {
      if (st.column === "terminal") {
        var tnote = el("div", "ln noteline");
        termBody.appendChild(tnote);
        nodes.push({ st: st, el: tnote, textNode: true });
      } else {
        var cnote = el("div", "statusline");
        chatBody.appendChild(cnote);
        nodes.push({ st: st, el: cnote, textNode: true });
      }
      return;
    }
    var side = st.track === "chat-user" ? "user" : "agent";
    var msg = el("div", "msg " + side + " " + st.mode);
    var meta = el("div", "meta");
    meta.appendChild(labelledEl("span", null, side === "user" ? "you" : "agent"));
    if (st.clock) { meta.appendChild(doc.createTextNode(" \u00b7 " + st.clock)); }
    var bub = el("div", "bubble");
    msg.appendChild(meta);
    msg.appendChild(bub);
    if (st.mode === "paste") { msg.appendChild(labelledEl("div", "note", "promptNote")); }
    if (st.mode === "report") { msg.appendChild(labelledEl("div", "note", "reportNote")); }
    chatBody.appendChild(msg);
    nodes.push({ st: st, el: msg, bub: bub, typing: st.mode === "type", rich: st.mode === "report",
                 richLang: null });
  });

  function fillRich(box, text) {
    while (box.firstChild) { box.removeChild(box.firstChild); }
    var re = /(\*\*[^*\n]+\*\*|`[^`\n]+`)/g;
    var last = 0, m;
    while ((m = re.exec(text)) !== null) {
      if (m.index > last) { box.appendChild(doc.createTextNode(text.slice(last, m.index))); }
      var token = m[0];
      if (token.charAt(0) === "*") { box.appendChild(el("strong", null, token.slice(2, -2))); }
      else { box.appendChild(el("code", null, token.slice(1, -1))); }
      last = m.index + token.length;
    }
    if (last < text.length) { box.appendChild(doc.createTextNode(text.slice(last))); }
  }

  function pad2(n) { return (n < 10 ? "0" : "") + n; }
  function fmt(ms) {
    var s = Math.max(0, Math.round(ms / 1000));
    return Math.floor(s / 60) + ":" + pad2(s % 60);
  }
  function realMsAt(pp) {
    var steps = D.steps, n = steps.length;
    if (!n) { return 0; }
    var i = 0;
    while (i + 1 < n && steps[i + 1].p <= pp) { i++; }
    var cur = steps[i];
    if (i + 1 < n) {
      var next = steps[i + 1];
      var span = next.p - cur.p;
      var frac = span > 0 ? Math.min(1, Math.max(0, (pp - cur.p) / span)) : 1;
      return cur.rt_ms + (next.rt_ms - cur.rt_ms) * frac;
    }
    return cur.rt_ms;
  }
  function clockLabel(pp) {
    var total = D.clock.start_s + Math.floor(realMsAt(pp) / 1000);
    total = ((total % 86400) + 86400) % 86400;
    return pad2(Math.floor(total / 3600)) + ":" + pad2(Math.floor((total % 3600) / 60)) + ":" +
           pad2(total % 60);
  }
  function atBottom(box) { return box.scrollHeight - box.scrollTop - box.clientHeight < 48; }
  function toggle(node, cls, on) {
    if (node.classList.contains(cls) !== on) { node.classList.toggle(cls, on); }
  }

  var p = 0, playing = false, rafId = null, lastNow = 0, lastRafAt = 0, activeTyping = null;

  function render(pp) {
    p = Math.max(0, Math.min(pp, D.total_ms));
    var pinTerm = atBottom(termBody), pinChat = atBottom(chatBody);
    var typingNow = null;
    for (var i = 0; i < nodes.length; i++) {
      var n = nodes[i], st = n.st, on = p >= st.p;
      if (n.lines) {
        for (var k = 0; k < n.el.length; k++) {
          toggle(n.el[k], "on", p >= st.p + k * D.playback.out_stagger_ms);
        }
        continue;
      }
      var visible = on && !(st.pe !== null && st.pe !== undefined && p >= st.pe);
      toggle(n.el, "on", visible);
      if (!visible) { continue; }
      if (n.typing) {
        var txt = n.ctx ? st.text : st.text[lang];
        var chars = Math.min(txt.length, Math.floor((p - st.p) / 1000 * (st.cps || 20)));
        var slice = txt.slice(0, chars);
        var target = n.ctx || n.bub;
        if (target.textContent !== slice) { target.textContent = slice; }
        if (p < st.p + st.d && chars < txt.length) { typingNow = n.el; }
      } else if (n.rich) {
        if (n.richLang !== lang) { fillRich(n.bub, st.text[lang]); n.richLang = lang; }
      } else if (n.textNode) {
        var noteText = st.text[lang];
        if (n.el.textContent !== noteText) { n.el.textContent = noteText; }
      } else if (n.bub) {
        var bubbleText = st.text[lang];
        if (n.bub.textContent !== bubbleText) { n.bub.textContent = bubbleText; }
      }
    }
    if (typingNow !== activeTyping) {
      if (activeTyping) { activeTyping.classList.remove("typing"); }
      if (typingNow) { typingNow.classList.add("typing"); }
      activeTyping = typingNow;
    }
    if (pinTerm) { termBody.scrollTop = termBody.scrollHeight; }
    if (pinChat) { chatBody.scrollTop = chatBody.scrollHeight; }
    termPane.classList.toggle("hasmore",
      termBody.scrollHeight - termBody.scrollTop - termBody.clientHeight > 4);
    chatPane.classList.toggle("hasmore",
      chatBody.scrollHeight - chatBody.scrollTop - chatBody.clientHeight > 4);
    var bubbles = chatBody.querySelectorAll(".bubble");
    for (var b = 0; b < bubbles.length; b++) {
      var over = bubbles[b].scrollHeight - bubbles[b].clientHeight > 6;
      toggle(bubbles[b], "scrollable", over);
    }
    byId("clock").textContent = clockLabel(p);
    var scrub = byId("scrub");
    if (doc.activeElement !== scrub) { scrub.value = Math.round(p / D.total_ms * 1000); }
    byId("tlabel").textContent = fmt(p) + " / " + fmt(D.total_ms);
  }

  var btnPlay = byId("btnPlay");
  function updatePlayButton() {
    while (btnPlay.firstChild) { btnPlay.removeChild(btnPlay.firstChild); }
    var key = playing ? "pause" : (p >= D.total_ms ? "replay" : "play");
    btnPlay.appendChild(icon(key === "pause" ? ICON_PAUSE : (key === "replay" ? ICON_REPLAY : ICON_PLAY)));
    btnPlay.title = S[lang][key];
    btnPlay.setAttribute("aria-label", S[lang][key]);
  }
  function advance(nowMs) {
    if (!lastNow) { lastNow = nowMs; }
    var dt = nowMs - lastNow;
    lastNow = nowMs;
    if (dt <= 0) { return; }
    p += dt;
    if (p >= D.total_ms) { p = D.total_ms; playing = false; updatePlayButton(); }
    render(p);
  }
  function frame(ts) {
    if (!playing) { return; }
    lastRafAt = ts;
    advance(ts);
    if (playing) { rafId = window.requestAnimationFrame(frame); }
  }
  function play() {
    if (p >= D.total_ms) { p = 0; }
    playing = true; lastNow = 0; lastRafAt = 0;
    updatePlayButton();
    rafId = window.requestAnimationFrame(frame);
  }
  function pause() {
    playing = false;
    if (rafId) { window.cancelAnimationFrame(rafId); }
    lastNow = 0; lastRafAt = 0;
    updatePlayButton();
  }
  window.setInterval(function () {
    if (!playing) { return; }
    var now = (window.performance && window.performance.now) ? window.performance.now() : Date.now();
    if (now - lastRafAt > 400) { advance(now); }
  }, 200);

  btnPlay.addEventListener("click", function () { if (playing) { pause(); } else { play(); } });
  byId("btnSkip").addEventListener("click", function () {
    pause(); p = D.total_ms; render(p); updatePlayButton();
  });
  byId("scrub").addEventListener("input", function (ev) {
    p = D.total_ms * (Number(ev.target.value) / 1000);
    lastNow = 0; lastRafAt = 0;
    render(p); updatePlayButton();
  });

  function postLang() {
    try {
      if (window.parent && window.self !== window.parent) {
        window.parent.postMessage({ type: "byre-demo-lang", lang: lang }, "*");
      }
    } catch (e) { /* a sandboxed parent may refuse the message; the page still works */ }
  }
  function applyLang() {
    doc.documentElement.lang = lang === "zh" ? "zh-CN" : "en";
    doc.title = D.title[lang];
    byId("title").textContent = D.title[lang];
    byId("sub").textContent = D.subtitle[lang];
    byId("chatHead").textContent = S[lang].chatHead;
    byId("termHead").textContent = S[lang].termHead;
    byId("caption").textContent = D.caption[lang];
    byId("captionSub").textContent = D.caption_sub[lang];
    var pipe = byId("pipeline");
    if (D.pipeline) { pipe.textContent = D.pipeline[lang]; pipe.style.display = ""; }
    else { pipe.textContent = ""; pipe.style.display = "none"; }
    byId("btnSkip").textContent = S[lang].skip;
    for (var i = 0; i < labelled.length; i++) {
      var value = S[lang][labelled[i].key];
      if (value !== undefined && value !== null) { labelled[i].el.textContent = value; }
    }
    for (var j = 0; j < nodes.length; j++) {
      if (nodes[j].titleKey) { nodes[j].el.title = S[lang][nodes[j].titleKey]; }
    }
    byId("langZh").classList.toggle("on", lang === "zh");
    byId("langEn").classList.toggle("on", lang === "en");
    render(p);
    updatePlayButton();
  }
  function setLang(next) {
    if (next !== "en" && next !== "zh") { return; }
    lang = next;
    applyLang();
    postLang();
  }
  byId("langZh").addEventListener("click", function () { setLang("zh"); });
  byId("langEn").addEventListener("click", function () { setLang("en"); });
  window.addEventListener("message", function (ev) {
    var msg = ev && ev.data;
    if (msg && msg.type === "byre-demo-lang") { setLang(msg.lang); }
  });

  var reduced = !!(window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches);
  applyLang();
  var tParam = params.get("t");
  if (tParam !== null && tParam !== "" && !isNaN(Number(tParam))) {
    p = Number(tParam); render(p);
  } else if (reduced) {
    p = D.total_ms; render(p);
  } else if (params.has("noplay")) {
    render(0);
  } else {
    render(0);
    window.setTimeout(play, 450);
  }
  updatePlayButton();
  postLang();
})();
</script>
</body>
</html>
"""


def render_html(data):
    return TEMPLATE.replace("__DATA_JSON__", data_json(data))


# ----------------------------------------------------------------------------------------------
# agent script export
# ----------------------------------------------------------------------------------------------
def export_script(scenario):
    """A bash script made only of the commands the scenario marks runnable."""
    lang = scenario.get("script_lang", "en")
    out = ["#!/usr/bin/env bash", "set -euo pipefail", ""]
    header = scenario.get("script_header")
    if header:
        for line in header[lang].split("\n"):
            out.append(("# " + line).rstrip())
        out.append("")
    out.append("# Generated by scripts/demo_kit.py from demos/%s.json (scenario version %d)."
               % (scenario["id"], scenario["version"]))
    out.append("# Every command below ran in the recorded session; nothing here is interactive.")
    out.append("")
    grouped = {name: [] for name in SECTIONS}
    for step in scenario["steps"]:
        if step.get("track") == "terminal" and step.get("kind") == "command" \
                and step.get("runnable") is True:
            grouped[step.get("section", "verify")].append(step)
    titles = {"setup": "setup", "verify": "verify", "cleanup": "cleanup"}
    for section in SECTIONS:
        steps = grouped[section]
        if not steps and section != "cleanup":
            continue
        out.append("# --- %s ---" % titles[section])
        if not steps:
            out.append("# nothing to clean up in this scenario")
            out.append("")
            continue
        for step in steps:
            why = step.get("why")
            if why:
                out.append("# %s" % why[lang].replace("\n", " "))
            expect = step.get("expect_exit")
            if expect is None or expect == 0:
                if expect == 0:
                    out.append("# expect exit code: 0")
                out.append(step["text"])
            else:
                # `set -e` would abort the script on the very exit code this step is proving, so
                # the expected non-zero status is asserted explicitly instead.
                out.append("# expect exit code: %d" % expect)
                out.append("set +e")
                out.append(step["text"])
                out.append("rc=$?")
                out.append("set -e")
                out.append('[ "$rc" -eq %d ] || { echo "expected exit %d, got $rc" >&2; exit 1; }'
                           % (expect, expect))
            out.append("")
    return "\n".join(out).rstrip("\n") + "\n"


# ----------------------------------------------------------------------------------------------
# commands
# ----------------------------------------------------------------------------------------------
def load_scenario(path):
    try:
        raw = Path(path).read_text(encoding="utf-8")
    except OSError as exc:
        raise Setup("cannot read %s: %s" % (path, exc))
    try:
        return json.loads(raw)
    except json.JSONDecodeError as exc:
        raise Setup("%s is not valid JSON: %s" % (path, exc))


def cmd_validate(args):
    scenario = load_scenario(args.scenario)
    errors, warnings = validate(scenario)
    for warning in warnings:
        print("WARN  %s" % warning)
    for error in errors:
        print("FAIL  %s" % error)
    if errors:
        print("FAIL: %d problem(s) in %s" % (len(errors), args.scenario))
        return 1
    print("OK: %s is a valid scenario (%d steps, %d assertion(s))"
          % (args.scenario, len(scenario["steps"]), len(scenario.get("assertions", []))))
    return 0


def build_one(scenario, out_path, write_script=True):
    data = build_data(scenario)
    page = render_html(data)
    out_path = Path(out_path)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text(page, encoding="utf-8")
    result = {
        "id": scenario["id"],
        "html": str(out_path),
        "html_bytes": len(page.encode("utf-8")),
        "html_sha256": sha256_hex(page),
        "playback_ms": data["total_ms"],
        "steps": len(data["steps"]),
    }
    if write_script:
        script = export_script(scenario)
        script_path = out_path.with_suffix(".agent.sh")
        script_path.write_text(script, encoding="utf-8")
        result["script"] = str(script_path)
        result["script_bytes"] = len(script.encode("utf-8"))
        result["script_sha256"] = sha256_hex(script)
    return result


def cmd_build(args):
    scenario = load_scenario(args.scenario)
    errors, warnings = validate(scenario)
    for warning in warnings:
        print("WARN  %s" % warning, file=sys.stderr)
    if errors:
        for error in errors:
            print("FAIL  %s" % error, file=sys.stderr)
        print("FAIL: %d problem(s); nothing was written" % len(errors), file=sys.stderr)
        return 1
    result = build_one(scenario, args.output, write_script=not args.no_script)
    if args.json:
        print(json.dumps(result, ensure_ascii=False, sort_keys=True))
    else:
        print("wrote %s (%d bytes, sha256 %s, playback %.1fs, %d steps)"
              % (result["html"], result["html_bytes"], result["html_sha256"],
                 result["playback_ms"] / 1000.0, result["steps"]))
        if "script" in result:
            print("wrote %s (%d bytes)" % (result["script"], result["script_bytes"]))
    return 0


def cmd_build_all(args):
    directory = Path(args.directory)
    if not directory.is_dir():
        raise Setup("%s is not a directory" % directory)
    files = sorted(directory.glob("*.json"))
    if not files:
        raise Setup("no scenario files (*.json) in %s" % directory)
    scenarios, problems = [], []
    for path in files:
        try:
            scenario = load_scenario(path)
        except Setup as exc:
            problems.append(str(exc))
            continue
        # demos/ also holds the JSON Schema itself; a document that declares $schema/$id is a
        # contract, not a scenario, and must not be validated as one.
        if isinstance(scenario, dict) and ("$schema" in scenario or "$id" in scenario):
            print("INFO  %s is a JSON Schema document, skipped" % path.name, file=sys.stderr)
            continue
        errors, warnings = validate(scenario)
        for warning in warnings:
            print("WARN  %s: %s" % (path.name, warning), file=sys.stderr)
        for error in errors:
            problems.append("%s: %s" % (path.name, error))
        if not errors:
            scenarios.append(scenario)
    if problems:
        for problem in problems:
            print("FAIL  %s" % problem, file=sys.stderr)
        print("FAIL: %d problem(s) in %d file(s); nothing was built"
              % (len(problems), len(files)), file=sys.stderr)
        return 2
    seen = {}
    for scenario in scenarios:
        if scenario["id"] in seen:
            raise Setup("duplicate scenario id %r" % scenario["id"])
        seen[scenario["id"]] = scenario["id"]
    out_dir = Path(args.output)
    built = []
    for scenario in scenarios:
        built.append(build_one(scenario, out_dir / (scenario["id"] + ".html"),
                               write_script=not args.no_scripts))
    print(json.dumps({"built": built}, ensure_ascii=False, sort_keys=True))
    return 0


# ----------------------------------------------------------------------------------------------
# verify
# ----------------------------------------------------------------------------------------------
DATA_BLOCK_RE = re.compile(
    r'<script id="demo-data" type="application/json">(.*?)</script>', re.S)

PROBE = """
<script>
(function () {
  var errs = [];
  window.addEventListener("error", function (e) { errs.push("error: " + (e.message || "")); });
  window.addEventListener("unhandledrejection", function (e) { errs.push("rejection: " + String(e.reason)); });
  var ce = window.console.error;
  window.console.error = function () {
    errs.push("console.error: " + Array.prototype.join.call(arguments, " "));
    ce.apply(window.console, arguments);
  };
  function count(sel) { return doc.querySelectorAll(sel).length; }
  var doc = document;
  window.addEventListener("load", function () {
    window.setTimeout(function () {
      var panes = doc.querySelectorAll("#termBody, #chatBody");
      var text = "";
      for (var i = 0; i < panes.length; i++) { text += panes[i].textContent; }
      var probe = doc.createElement("div");
      probe.id = "probe";
      probe.textContent = JSON.stringify({
        errors: errs,
        termOn: count("#termBody .ln.on"),
        termAll: count("#termBody .ln"),
        chatOn: count("#chatBody .msg.on"),
        chatAll: count("#chatBody .msg"),
        notes: count("#chatBody .statusline") + count("#termBody .ln.noteline"),
        paneScripts: count("#termBody script") + count("#chatBody script"),
        clock: (doc.getElementById("clock") || {}).textContent,
        tlabel: (doc.getElementById("tlabel") || {}).textContent,
        lang: doc.documentElement.lang,
        title: doc.title,
        marker: __MARKER__ ? text.indexOf(__MARKER__) >= 0 : null,
        bodyClass: doc.body.className
      });
      doc.body.appendChild(probe);
    }, __DELAY__);
  });
})();
</script>
"""


def find_chromium(explicit):
    if explicit:
        return explicit if Path(explicit).exists() else None
    for name in ("chromium", "chromium-browser", "google-chrome", "chrome"):
        found = shutil.which(name)
        if found:
            return found
    return None


def run_probe(chromium, page_html, query, reduced, marker, delay_ms, budget_ms):
    # The marker is written into the probe's own script block, so it gets the same escaping the
    # data block gets: a marker that contains "</script>" would otherwise end the probe and run.
    marker_json = "null"
    if marker:
        marker_json = (json.dumps(marker).replace("<", "\\u003c").replace(">", "\\u003e")
                       .replace("&", "\\u0026"))
    probe = PROBE.replace("__MARKER__", marker_json).replace("__DELAY__", str(delay_ms))
    with tempfile.TemporaryDirectory(prefix="demo-kit-probe-") as tmp:
        path = Path(tmp) / "probe.html"
        path.write_text(page_html.replace("</body>", probe + "</body>"), encoding="utf-8")
        cmd = [chromium, "--headless=new", "--no-sandbox", "--disable-gpu",
               "--disable-dev-shm-usage", "--window-size=1440,900",
               "--user-data-dir=%s" % (Path(tmp) / "profile"),
               "--virtual-time-budget=%d" % budget_ms, "--dump-dom",
               "file://%s%s" % (path, query)]
        if reduced:
            cmd.insert(1, "--force-prefers-reduced-motion")
        try:
            proc = subprocess.run(cmd, capture_output=True, text=True, timeout=300)
        except (OSError, subprocess.TimeoutExpired) as exc:
            return {"error": "chromium failed: %s" % exc}
    dom = proc.stdout or ""
    m = re.search(r'<div id="probe">(.*?)</div>', dom, re.S)
    if not m:
        tail = (dom[-400:] or (proc.stderr or "")[-400:]).replace("\n", " ")
        return {"error": "probe did not report; dom tail: %s" % tail}
    try:
        return json.loads(html_mod.unescape(m.group(1)))
    except json.JSONDecodeError as exc:
        return {"error": "probe output is not JSON: %s" % exc}


def expected_counts(scenario):
    terminal = 0
    chat = 0
    notes = 0
    for step in scenario["steps"]:
        if step["track"] == "terminal":
            if step["kind"] == "output":
                terminal += len(step["text"].split("\n"))
            else:
                terminal += 1
        elif step["track"] == "note":
            notes += 1
        else:
            chat += 1
    return terminal, chat, notes


def cmd_verify(args):
    scenario = load_scenario(args.scenario)
    findings = []
    notes_ran = []
    errors, warnings = validate(scenario)
    for warning in warnings:
        print("WARN  %s" % warning)
    for error in errors:
        findings.append("scenario: %s" % error)
    if errors:
        for finding in findings:
            print("FAIL  %s" % finding)
        return 1

    try:
        page = Path(args.html).read_text(encoding="utf-8")
    except OSError as exc:
        raise Setup("cannot read %s: %s" % (args.html, exc))

    match = DATA_BLOCK_RE.search(page)
    if not match:
        findings.append("html: the demo data block is missing")
        block = ""
    else:
        block = match.group(1)
        if "<" in block or ">" in block or "&" in block:
            findings.append("html: the data block contains unescaped <, > or &")
        if "</script" in block.lower():
            findings.append("html: the data block contains a literal </script")
        try:
            data = json.loads(block)
        except json.JSONDecodeError as exc:
            findings.append("html: the data block is not JSON: %s" % exc)
            data = None
        if data is not None:
            if data.get("id") != scenario["id"]:
                findings.append("html: data block id %r does not match the scenario" % data.get("id"))
            if len(data.get("steps", [])) != len(scenario["steps"]):
                findings.append("html: %d steps in the data block, %d in the scenario"
                                % (len(data.get("steps", [])), len(scenario["steps"])))
            built, total = schedule(scenario)
            if data.get("total_ms") != total:
                findings.append("html: total_ms %r does not match the recomputed %r"
                                % (data.get("total_ms"), total))
            for idx, item in enumerate(scenario.get("assertions", [])):
                expect = item["expect"]
                track = item.get("track", "any")
                haystack = _assertion_haystack_data(data, track)
                if expect not in haystack:
                    findings.append("assertion %s: %r is not in the built %s track"
                                    % (item["id"], expect, track))

    for label, found in scan_forbidden(page):
        findings.append("html: forbidden string %s (%r)" % (label, found))
    for path, value in iter_strings(scenario):
        for label, found in scan_forbidden(value):
            findings.append("scenario %s: forbidden string %s (%r)" % (path, label, found))

    for needle, why in (("innerHTML", "the runtime must not assign markup"),
                        ("outerHTML", "the runtime must not assign markup"),
                        ("insertAdjacentHTML", "the runtime must not assign markup"),
                        ("document.write", "the runtime must not write markup")):
        if needle in page:
            findings.append("html: %s (%s)" % (needle, why))
    for needle in ('id="btnPlay"', 'id="btnSkip"', 'id="scrub"', 'id="clock"',
                   'id="langZh"', 'id="langEn"', "prefers-reduced-motion",
                   "byre-demo-lang", "postMessage"):
        if needle not in page:
            findings.append("html: expected %s in the page" % needle)

    script_path = Path(args.html).with_suffix(".agent.sh")
    if script_path.exists():
        script = script_path.read_text(encoding="utf-8")
        if not script.startswith("#!/usr/bin/env bash\nset -euo pipefail"):
            findings.append("script: missing shebang or set -euo pipefail")
        for label, found in scan_forbidden(script):
            findings.append("script: forbidden string %s (%r)" % (label, found))
        for label, pat in RUNNABLE_GUARD:
            m = pat.search(script)
            if m:
                findings.append("script: %s (%r)" % (label, m.group(0)))
        notes_ran.append("static script check (%s)" % script_path.name)

    if not args.no_browser:
        chromium = find_chromium(args.chromium)
        if not chromium:
            notes_ran.append("browser checks skipped: no chromium found")
        else:
            notes_ran.append("browser checks with %s" % chromium)
            term_total, chat_total, note_total = expected_counts(scenario)
            _, total = schedule(scenario)
            final = run_probe(chromium, page, "?noplay&t=%d" % total, False, None, 300, 8000)
            if "error" in final:
                findings.append("browser(final state): %s" % final["error"])
            else:
                findings.extend(_probe_findings("final state", final, term_total, chat_total, note_total))
            reduced = run_probe(chromium, page, "", True, None, 300, 8000)
            if "error" in reduced:
                findings.append("browser(reduced motion): %s" % reduced["error"])
            else:
                findings.extend(_probe_findings("reduced motion", reduced, term_total, chat_total,
                                                note_total))
            auto = run_probe(chromium, page, "", False, None, 2500, 20000)
            if "error" in auto:
                findings.append("browser(autoplay): %s" % auto["error"])
            else:
                if auto.get("errors"):
                    findings.append("browser(autoplay): %s" % "; ".join(auto["errors"]))
                if not auto.get("chatOn"):
                    findings.append("browser(autoplay): nothing was revealed after 2.5s")

    for note in notes_ran:
        print("INFO  %s" % note)
    for finding in findings:
        print("FAIL  %s" % finding)
    if findings:
        print("FAIL: %d finding(s)" % len(findings))
        return 1
    print("OK: %s verifies against %s (%d steps, %d assertion(s))"
          % (args.html, args.scenario, len(scenario["steps"]), len(scenario.get("assertions", []))))
    return 0


def _assertion_haystack_data(data, track):
    parts = []
    for step in data.get("steps", []):
        if track != "any" and step.get("track") != track:
            continue
        if step.get("lines"):
            parts.extend(line["t"] for line in step["lines"])
        text = step.get("text")
        if isinstance(text, str):
            parts.append(text)
        elif isinstance(text, dict):
            parts.extend(str(v) for v in text.values())
    return "\n".join(parts)


def _probe_findings(label, probe, term_total, chat_total, note_total):
    out = []
    if probe.get("errors"):
        out.append("%s: page errors: %s" % (label, "; ".join(probe["errors"])))
    if probe.get("termAll") != term_total:
        out.append("%s: %s terminal lines rendered, expected %d"
                   % (label, probe.get("termAll"), term_total))
    if probe.get("chatAll") != chat_total:
        out.append("%s: %s chat messages rendered, expected %d"
                   % (label, probe.get("chatAll"), chat_total))
    if probe.get("notes") != note_total:
        out.append("%s: %s notes rendered, expected %d" % (label, probe.get("notes"), note_total))
    if probe.get("termOn") != term_total or probe.get("chatOn") != chat_total:
        out.append("%s: final state is incomplete (terminal %s/%s, chat %s/%s)"
                   % (label, probe.get("termOn"), term_total, probe.get("chatOn"), chat_total))
    if probe.get("paneScripts"):
        out.append("%s: %s script element(s) inside the panes" % (label, probe.get("paneScripts")))
    return out


# ----------------------------------------------------------------------------------------------
# CLI
# ----------------------------------------------------------------------------------------------
def build_parser():
    parser = argparse.ArgumentParser(
        prog="demo_kit.py", description="scenario-to-demo engine for the byre docs")
    parser.add_argument("--schema", action="store_true", help="print the scenario JSON Schema")
    parser.add_argument("--example", action="store_true", help="print a minimal valid scenario")
    parser.add_argument("--forbidden", action="store_true", help="print the forbidden patterns")
    sub = parser.add_subparsers(dest="command")

    p_validate = sub.add_parser("validate", help="check a scenario against the schema and the gates")
    p_validate.add_argument("scenario")
    p_validate.set_defaults(func=cmd_validate)

    p_build = sub.add_parser("build", help="render one scenario to a self-contained page")
    p_build.add_argument("scenario")
    p_build.add_argument("-o", "--output", required=True)
    p_build.add_argument("--json", action="store_true", help="print a machine-readable summary")
    p_build.add_argument("--no-script", action="store_true", help="do not write the .agent.sh")
    p_build.set_defaults(func=cmd_build)

    p_all = sub.add_parser("build-all", help="validate every scenario in a directory, then build")
    p_all.add_argument("directory")
    p_all.add_argument("-o", "--output", required=True)
    p_all.add_argument("--no-scripts", action="store_true", help="do not write .agent.sh files")
    p_all.add_argument("--json", action="store_true",
                       help="accepted for symmetry with build; the summary is always JSON")
    p_all.set_defaults(func=cmd_build_all)

    p_verify = sub.add_parser("verify", help="static and optional browser verification")
    p_verify.add_argument("scenario")
    p_verify.add_argument("html")
    p_verify.add_argument("--chromium", help="path to a chromium/chrome binary")
    p_verify.add_argument("--no-browser", action="store_true", help="static checks only")
    p_verify.set_defaults(func=cmd_verify)
    return parser


def main(argv=None):
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        if args.schema:
            print(json.dumps(SCHEMA, ensure_ascii=False, indent=2, sort_keys=True))
            return 0
        if args.example:
            print(json.dumps(EXAMPLE, ensure_ascii=False, indent=2))
            return 0
        if args.forbidden:
            for label, pat in FORBIDDEN:
                print("%-34s %s" % (label, pat.pattern))
            for label, pat in RUNNABLE_GUARD:
                print("%-34s %s  (runnable commands only)" % (label, pat.pattern))
            return 0
        if not getattr(args, "func", None):
            parser.print_help()
            return 2
        return args.func(args)
    except Setup as exc:
        print("error: %s" % exc, file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())

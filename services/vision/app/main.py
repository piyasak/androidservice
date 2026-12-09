"""DroidFleet vision service: an optional, replaceable UI action proposer.

It receives a goal and an accessibility tree, and returns *proposals* only. It never talks to
devices. Screen text is untrusted input: it is matched as data, never interpreted as instructions.
The control plane re-validates every proposal against the live screen and its policy, and a human
must approve before anything executes.

This reference implementation is a deterministic keyword heuristic (model "heuristic-v1"). Swap it
for an LLM/VLM-backed implementation behind the same schema if you have one approved for use.
"""

from __future__ import annotations

import re
from typing import Literal

from fastapi import FastAPI
from pydantic import BaseModel, Field, field_validator

MAX_NODES = 2000
MAX_DEPTH = 40
MODEL = "heuristic-v1"


class UINode(BaseModel):
    resource_id: str = Field(default="", max_length=256)
    text: str = Field(default="", max_length=1000)
    content_desc: str = Field(default="", max_length=1000)
    class_: str = Field(default="", max_length=256, alias="class")
    bounds: list[int] = Field(default_factory=lambda: [0, 0, 0, 0], min_length=4, max_length=4)
    clickable: bool = False
    password: bool = False
    enabled: bool = True
    children: list["UINode"] = Field(default_factory=list)

    model_config = {"populate_by_name": True}


class ProposeRequest(BaseModel):
    goal: str = Field(min_length=1, max_length=300)
    ui_tree: UINode

    @field_validator("ui_tree")
    @classmethod
    def bounded(cls, tree: UINode) -> UINode:
        count = 0

        def walk(n: UINode, depth: int) -> None:
            nonlocal count
            count += 1
            if count > MAX_NODES or depth > MAX_DEPTH:
                raise ValueError("ui_tree too large")
            for c in n.children:
                walk(c, depth + 1)

        walk(tree, 0)
        return tree


class Selector(BaseModel):
    by: Literal["id", "text", "desc"]
    value: str = Field(min_length=1, max_length=256)


class Proposal(BaseModel):
    action: Literal["tap", "type_text", "key", "wait"]
    selector: Selector | None = None
    text: str | None = Field(default=None, max_length=256)
    key: Literal["back", "home", "enter"] | None = None
    rationale: str = Field(max_length=300)
    confidence: float = Field(ge=0, le=1)


class ProposeResponse(BaseModel):
    proposals: list[Proposal]
    model: str = MODEL


app = FastAPI(title="DroidFleet vision (heuristic)", version="0.1.0", docs_url=None, redoc_url=None)

_WORD = re.compile(r"[a-z0-9]+")
_STOP = {"the", "a", "an", "to", "on", "in", "of", "and", "please", "then", "button", "screen", "app", "tap", "click", "press", "open"}
_QUOTED = re.compile(r"[\"“']([^\"”']{1,256})[\"”']")


def _words(s: str) -> set[str]:
    return {w for w in _WORD.findall(s.lower()) if w not in _STOP and len(w) > 1}


def _flatten(n: UINode) -> list[UINode]:
    out = [n]
    for c in n.children:
        out.extend(_flatten(c))
    return out


def _label(n: UINode) -> str:
    rid = n.resource_id.rsplit("/", 1)[-1].replace("_", " ")
    return " ".join(x for x in (n.text, n.content_desc, rid) if x)


def _selector(n: UINode) -> Selector | None:
    if n.resource_id:
        return Selector(by="id", value=n.resource_id)
    if n.text:
        return Selector(by="text", value=n.text[:256])
    if n.content_desc:
        return Selector(by="desc", value=n.content_desc[:256])
    return None


def propose(goal: str, tree: UINode) -> list[Proposal]:
    goal_l = goal.lower()
    out: list[Proposal] = []
    if re.search(r"\b(go )?back\b", goal_l):
        out.append(Proposal(action="key", key="back", rationale="goal asks to go back", confidence=0.7))
    if re.search(r"\bhome\b", goal_l) and "home screen" in goal_l:
        out.append(Proposal(action="key", key="home", rationale="goal asks for the home screen", confidence=0.7))

    goal_words = _words(goal)
    scored: list[tuple[float, UINode]] = []
    for n in _flatten(tree):
        if not n.enabled or not (n.clickable or n.resource_id):
            continue
        words = _words(_label(n))
        if not words:
            continue
        overlap = len(goal_words & words)
        if overlap == 0:
            continue
        score = overlap / max(len(words), 1)
        if n.clickable:
            score += 0.2
        scored.append((min(score, 1.0), n))
    scored.sort(key=lambda t: t[0], reverse=True)
    for score, n in scored[:3]:
        sel = _selector(n)
        if sel is None:
            continue
        out.append(Proposal(action="tap", selector=sel, rationale=f"element label matches goal words: {_label(n)[:120]}", confidence=round(0.4 + 0.5 * score, 2)))

    m = _QUOTED.search(goal)
    if m and re.search(r"\b(type|enter|write)\b", goal_l):
        out.append(Proposal(action="type_text", text=m.group(1), rationale="goal contains quoted text to type", confidence=0.6))
    return out[:5]


@app.get("/healthz")
def healthz() -> dict[str, str]:
    return {"status": "ok", "model": MODEL}


@app.post("/v1/propose", response_model=ProposeResponse)
def propose_endpoint(req: ProposeRequest) -> ProposeResponse:
    return ProposeResponse(proposals=propose(req.goal, req.ui_tree))

"""Prepare a private, version-blind review of potential equivalent passages.

The page has no network dependencies. Only approved alternatives are imported.
The original frozen suite stays immutable, and both arms use the same decisions.
"""

import argparse
import html
import json
import os
import secrets
import random
from pathlib import Path


def loc(r):
    return (
        r["episode_id"],
        r["source_version"],
        r["fragment_order"],
        r["text"],
        r["person_id"],
    )


def write_private(path, data):
    with os.fdopen(
        os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), "w"
    ) as out:
        out.write(data)


def prepare(args):
    questions = json.loads(args.questions.read_text())
    runs = [
        {r["id"]: r for r in (json.loads(l) for l in f.read_text().splitlines() if l)}
        for f in args.run
    ]
    entries = {}
    blocks = []
    candidates = []
    rng = random.SystemRandom()
    for q in questions:
        window = 10 if q["category"] == "cross" else 5
        for g, group in enumerate(q["required_groups"]):
            agreed = {loc(r) for r in group}
            relevant = {}
            results = [(run[q["id"]].get("hits") or [])[:window] for run in runs]
            if all(any(loc(r) in agreed for r in rows) for rows in results):
                continue
            for rows in results:
                for r in rows:
                    if loc(r) in agreed or r.get("person_id") != q["person_id"]:
                        continue
                    # Nearby passages in the same recording are real disputes
                    # worth reading first. Other nominated passages can be
                    # supplied with --nominees, including a different episode.
                    if any(
                        r["episode_id"] == x["episode_id"]
                        and r["source_version"] == x["source_version"]
                        and abs(r["fragment_order"] - x["fragment_order"]) <= 2
                        for x in group
                    ):
                        relevant[loc(r)] = r
            for r in relevant.values():
                candidates.append((q, g, group, r))
    if args.nominees:
        by_id = {q["id"]: q for q in questions}
        for row in json.loads(args.nominees.read_text()):
            q = by_id[row["id"]]
            g = row["group"]
            candidates.append((q, g, q["required_groups"][g], row["source"]))
    rng.shuffle(candidates)
    seen = set()
    for q, g, group, r in candidates:
        key = (q["id"], g, loc(r))
        if key in seen:
            continue
        seen.add(key)
        token = secrets.token_hex(8)
        entries[token] = {"id": q["id"], "group": g, "source": r}
        reference = " ".join(x["text"] for x in group)
        blocks.append(f"""<section data-token="{token}"><h2>{len(blocks) + 1}. {html.escape(q["question"])}</h2>
<p><strong>要核对的原话</strong><br>{html.escape(reference)}</p>
<p><strong>另一个可能回答同一问题的片段</strong><br>{html.escape(r["text"])}</p>
<label>判断 <select><option value="">待审</option><option value="yes">同样能直接回答所问要点</option>
<option value="no">证据不足或说的是另一件事</option><option value="uncertain">暂时无法判断</option></select></label>
<label>理由 <input placeholder="通过时填写依据，例如明确说出了哪一层意思"></label></section>""")
    write_private(args.key, json.dumps(entries, ensure_ascii=False))
    page = (
        """<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>播客原话盲核</title>
<style>body{max-width:52rem;margin:2rem auto;padding:0 1rem;font:17px/1.65 system-ui;color:#28231d;background:#faf8f1}section{padding:1rem 0;border-bottom:1px solid #cbbfae}h1{font-size:1.6rem}h2{font-size:1.15rem}label{display:block;margin:.7rem 0}select,input,button{font:inherit}input{width:min(34rem,90%)}button{padding:.25rem 1rem}</style>
<h1>播客原话盲核</h1><p>判断候选原话能否回答与参考原话相同的要点。只谈及同一主题不算通过。请区分说话人的提问、转述和主张。两期比较按当前显示的一侧判断。</p>
<label>评阅人 <input id="reviewer" autocomplete="off"></label>
"""
        + "".join(blocks)
        + """
<p><button id="save">导出已审判断</button> <output id="status" aria-live="polite"></output></p>
<details id="copy" hidden><summary>查看或复制已导出的判断</summary><textarea readonly rows="8" style="width:100%"></textarea></details>
<script>
const sections=[...document.querySelectorAll('section')];
const reviewKey='persona-review:'+sections.map(s=>s.dataset.token).join(',');
const reviewerField=document.querySelector('#reviewer');
const draft=()=>({reviewer:reviewerField.value,rows:sections.map(s=>[s.querySelector('select').value,s.querySelector('input').value])});
try{
 const saved=JSON.parse(localStorage.getItem(reviewKey));
 if(saved && Array.isArray(saved.rows) && saved.rows.length===sections.length){
  reviewerField.value=saved.reviewer;
  sections.forEach((s,i)=>{s.querySelector('select').value=saved.rows[i][0];s.querySelector('input').value=saved.rows[i][1];});
 }
}catch{}
document.addEventListener('input',()=>{try{localStorage.setItem(reviewKey,JSON.stringify(draft()));}catch{}});
document.querySelector('#save').onclick=()=>{
 const reviewer=document.querySelector('#reviewer').value.trim(),status=document.querySelector('#status');
 if(!reviewer){status.textContent='请填写评阅人';return;}
 const decisions=[];
 for(const section of document.querySelectorAll('section')){
  const decision=section.querySelector('select').value,reason=section.querySelector('input').value.trim();
  if(!decision)continue;
  if(decision==='yes'&&!reason){section.querySelector('input').focus();status.textContent='通过的片段需要理由';return;}
  decisions.push({token:section.dataset.token,decision,reason,reviewer});
 }
 if(!decisions.length){status.textContent='请先选择至少一项判断';return;}
 const data=JSON.stringify(decisions,null,2),copy=document.querySelector('#copy');
 copy.hidden=false;copy.querySelector('textarea').value=data;
 const link=document.createElement('a'),url=URL.createObjectURL(new Blob([data],{type:'application/json'}));
 link.href=url;link.download='persona-review-decisions.json';link.click();setTimeout(()=>URL.revokeObjectURL(url),1000);
 status.textContent='已准备 '+decisions.length+' 项判断。下载文件名为 persona-review-decisions.json，也可以在下方复制。';
};
</script></html>"""
    )
    write_private(args.page, page)
    print("blind review entries", len(entries))


def apply(args):
    entries = json.loads(args.key.read_text())
    results = json.loads(args.decisions.read_text())
    accepted = []
    seen = set()
    for d in results:
        if (
            d["token"] in seen
            or d["decision"] not in ("yes", "no", "uncertain")
            or not d["reviewer"].strip()
        ):
            raise ValueError("invalid or duplicate review")
        seen.add(d["token"])
        row = entries[d["token"]]
        if d["decision"] == "yes":
            if not d["reason"].strip():
                raise ValueError("missing reason")
            accepted.append({**row, "reviewer": d["reviewer"], "reason": d["reason"]})
    write_private(args.out, json.dumps(accepted, ensure_ascii=False, indent=2))
    print(
        "reviewed",
        len(seen),
        "accepted",
        len(accepted),
        "pending",
        len(entries) - len(seen),
    )


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    sub = cli.add_subparsers(required=True)
    prep = sub.add_parser("prepare")
    prep.set_defaults(func=prepare)
    for name in ("questions", "page", "key"):
        prep.add_argument("--" + name, type=Path, required=True)
    prep.add_argument("--run", type=Path, action="append", required=True)
    prep.add_argument("--nominees", type=Path)
    imp = sub.add_parser("apply")
    imp.set_defaults(func=apply)
    for name in ("decisions", "key", "out"):
        imp.add_argument("--" + name, type=Path, required=True)
    options = cli.parse_args()
    options.func(options)

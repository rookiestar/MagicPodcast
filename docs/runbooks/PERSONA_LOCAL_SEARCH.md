# 单集助手的人物原话检索

单集助手用主库核实当前人物、逐字稿版本和段落，用本机进程补充关键词检索。模型只能给已经通过访问和归属检查的片段评分。后台建立全库当前逐字稿的向量，用户纠正人物后可直接复用原文的向量。共享检索入口支持按来源类型、人物和单集限制。当前仅为逐字稿建立向量，人工备注可由本集现有授权传入回答模型，须标明作者。公开补搜只接收人物公开身份和问题关键词。

标准档的独立普通库内问题在原话已经找齐、证据核对仍超过 12 秒时，可以用同一档模型与同一组原话再核对一次。补充核对最长 11 秒，只有给出完整短答并能逐字定位到当前本人原话时才可提前返回。它与跨集问题的提前核对共用一个额外执行位置，繁忙时直接等待当前回答。读者取消或其中一路给出可用结果后，取消余下的核对。

## 在 Mac mini 上准备

Python 3.12、固定依赖和模型文件存放在仓库以外。服务进程全程离线，首次准备环境和下载模型时需要联网。下面从仓库根目录执行。将 `MP_TRANSCRIPT_DB` 指向要读取的 SQLite 库。验收使用隔离资料副本。

```sh
export MP_PERSONA_ROOT="$HOME/.local/share/magicpodcast/persona-index"
install -d -m 700 "$MP_PERSONA_ROOT"
python3.12 -m venv "$MP_PERSONA_ROOT/venv"
"$MP_PERSONA_ROOT/venv/bin/pip" install -r backend/scripts/persona-requirements.txt
"$MP_PERSONA_ROOT/venv/bin/python" - <<'PY'
import os
from pathlib import Path
from huggingface_hub import snapshot_download
root=Path(os.environ["MP_PERSONA_ROOT"])
for name, revision in [
    ("bge-small-zh-v1.5", "7999e1d3359715c523056ef9478215996d62a620"),
    ("bge-reranker-base", "2cfc18c9415c912f9d8155881c133215df768a70"),
]:
    snapshot_download("BAAI/"+name, revision=revision, local_dir=root/name,
                      allow_patterns=["*.json","*.txt","sentencepiece.bpe.model","model.safetensors"])
PY
```

BGE-small-zh-v1.5 产生 512 维向量。可选的 BGE-reranker-base 对小批候选原话重新排序。服务启动时校验两套权重的 SHA-256。分词器、文档窗口、重叠范围与查询前缀都参与索引版本计算。模型来源见 [BGE-small](https://huggingface.co/BAAI/bge-small-zh-v1.5) 和 [BGE reranker](https://huggingface.co/BAAI/bge-reranker-base)。

需要进一步核对换说法的提问时，可在同一进程加载 Qwen3-Reranker-0.6B。先把权重下载到本机，再给前台进程或 LaunchAgent 生成命令同时传入 `--reranker` 和 `--shortlist-reranker <本机目录>`。它只给最多 26 个已通过归属校验的候选原话排序，向量继续使用 BGE 的 512 维索引。启动时校验权重，`status` 中的 `shortlist_reranker` 表示本次是否已经加载。复测首段有效回答和完整回答的时间后，再决定是否启用。[Qwen 官方模型说明](https://huggingface.co/Qwen/Qwen3-Reranker-0.6B)

```sh
"$MP_PERSONA_ROOT/venv/bin/python" - <<'PYMODEL'
import os
from pathlib import Path
from huggingface_hub import snapshot_download
snapshot_download("Qwen/Qwen3-Reranker-0.6B", revision="e61197ed45024b0ed8a2d74b80b4d909f1255473",
                  local_dir=Path(os.environ["MP_PERSONA_ROOT"])/"qwen3-reranker-0.6b",
                  allow_patterns=["*.json", "*.txt", "model.safetensors"])
PYMODEL
```

中英混用的单集可选配本地 CC-CEDICT。下载并保留原始 gzip 文件，在启动或生成 LaunchAgent 时传入 `--dictionary <文件>`。评测使用 2026-12-11 的版本，压缩包 SHA-256 为 `9ae19d23c0e0012c3657218236d2cad0486a46f5a4b76b23934b0a8cf4402755`。运行状态会显示实际词典摘要。词典提供候选译词，仅当英文词出现在当前有权检索的原文里才参与排序。MDBG 发布的 CC-CEDICT 采用 CC BY-SA 4.0 许可，随原包保留署名与许可说明。[词典发布页](https://www.mdbg.net/chinese/dictionary?page=cc-cedict)

## 启动、切换和恢复

```sh
: "${MP_TRANSCRIPT_DB:?请先指定主库或隔离副本的绝对路径}"
export MP_PERSONA_PY="$MP_PERSONA_ROOT/venv/bin/python"
export MP_PERSONA_SCRIPT="$PWD/backend/scripts/persona_semantics.py"
export MP_PERSONA_GEN="$MP_PERSONA_ROOT/v1.sock"
"$MP_PERSONA_PY" "$MP_PERSONA_SCRIPT" serve \
  --source "$MP_TRANSCRIPT_DB" --index "$MP_PERSONA_ROOT/vectors.sqlite" \
  --model "$MP_PERSONA_ROOT/bge-small-zh-v1.5" \
  --reranker "$MP_PERSONA_ROOT/bge-reranker-base" --socket "$MP_PERSONA_GEN"
```

正式启用常驻运行时，从稳定的发布目录生成用户级 launchd 配置。它通过 `RunAtLoad` 和 `KeepAlive` 恢复同一代，单独记录进程日志。前台测试命令和常驻服务应分别运行，以便每代只有一个进程。索引目录仅当前账号可访问。

```sh
export MP_PERSONA_PLIST="$HOME/Library/LaunchAgents/cn.rookiestar.magicpodcast-persona-v1.plist"
python3 scripts/persona-launch-agent.py --python "$MP_PERSONA_PY" \
  --source "$MP_TRANSCRIPT_DB" --root "$MP_PERSONA_ROOT" \
  --model "$MP_PERSONA_ROOT/bge-small-zh-v1.5" \
  --reranker "$MP_PERSONA_ROOT/bge-reranker-base" --generation v1 > "$MP_PERSONA_PLIST"
plutil -lint "$MP_PERSONA_PLIST"
launchctl bootstrap "gui/$(id -u)" "$MP_PERSONA_PLIST"
```

需要停用这一代时，运行 `launchctl bootout "gui/$(id -u)" "$MP_PERSONA_PLIST"`。单独启停索引进程时，网站和单集加工可继续工作。

在另一个终端使用相同变量检查状态。首次构建期间原入口继续提供关键词结果。达到全量覆盖并完成对账后再激活，由检索服务在每次请求时解析当前套接字。

```sh
"$MP_PERSONA_PY" "$MP_PERSONA_SCRIPT" status --socket "$MP_PERSONA_GEN"
"$MP_PERSONA_PY" "$MP_PERSONA_SCRIPT" activate --socket "$MP_PERSONA_GEN" \
  --live-socket "$MP_PERSONA_ROOT/current.sock"
"$MP_PERSONA_PY" "$MP_PERSONA_SCRIPT" pause --socket "$MP_PERSONA_GEN"
"$MP_PERSONA_PY" "$MP_PERSONA_SCRIPT" resume --socket "$MP_PERSONA_GEN"
```

默认连接上述 `current.sock`。隔离测试可用 `MAGICPODCAST_PERSONA_VECTOR_SOCKET` 指定独立连接。显式设为空值时使用关键词。进程停止或未就绪时，前端显示当前可用范围。没有重排模型时，省略 `--reranker` 即可运行关键词与向量融合。

更新模型或切段参数时，为新一代指定单独的套接字，核对 `ready == eligible` 后运行 `activate`。回退时启动保留的旧代并对它再次执行 `activate`。索引文件各代分开记录编码进度，可用独立文件控制重建空间。停机后重启同一代会补齐缺失内容。主库和不可变逐字稿仍是内容与归属的依据。

## 跨集提问如何找齐两方

单集助手先在读者有权查看的逐字稿里，找目标人物已经确认的发言。遇到跨集比较，回答模型会读首批原话、节目名和相关章节名。节目和章节帮它决定去哪里找；回答中的观点需要由原话支持。

使用标准回答档直接提问时，如果两期依据都在首批结果中，模型可以同时给出回答。服务逐方核对节目编号、逐字引文和正文引用。两方必须来自不同单集，索引覆盖须完整。涉及选区、私人备注或上一轮对话时，沿用相应的完整作答流程。

缺一方时，Mac mini 复用本机的向量和关键词查找，再对候选原话排序。服务在使用补查结果前重新检查人物归属和版本。标准档可以在补查后核对证据的同时起草正文，同一时间最多提前起草一份。核对通过后才向读者展示；依据不足时取消草稿，进入原有的公开资料补搜流程。补查超时或本机模型忙时，助手保留首轮结果并说明覆盖情况。

跨集问题有时包含两个可以独立回答的子问题。在标准档、未附选区或私人备注、没有上一轮对话且索引覆盖完整时，助手可先用已经确认的本人原话回答其中一方。读者会在回答旁看到实际出处，可以直接打开原文。另一方继续检索。每次证据列表更新时都按单集、版本、段落、人物及原文重新定位；原话不在新列表时撤下相应段落。若来源或归属已失效，终止旧回答并支持重试。额外核对最多占用一个候补生成名额，超过 17.5 秒会取消，完整回答继续。

普通单段问题可以在同一次模型调用中核对依据并生成回答。服务逐段检查引用的文字是否确实出现在该人物的原话中，再添加出处。需要比较、推演或用到授权备注和选区时，由完整回答流程处理。速度评测应记录实际走过的路径，并分别保留简单问题与跨集问题的耗时。

## 核对运行成本

`status` 给出当前有效段数、已就绪段数、去重文本数、模型代号、暂停状态与最近对账时间。进程峰值驻留内存和 Metal 驱动占用分开记录。每千段编码耗时按本进程实际编码的去重文本计算，完整重建耗时另从启动量到全部就绪。索引体积含 SQLite 的日志与共享内存文件；重建时同时记录新旧索引和两套权重的实际占用。

召回和真实响应时间通过原有单集页判定。逐题记录、浏览器计时和故障样本的运行方法见[人物检索评测说明](../../backend/internal/personaqa/testdata/persona-retrieval-evaluation.md)。

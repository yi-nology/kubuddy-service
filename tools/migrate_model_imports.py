#!/usr/bin/env python3
"""把手写代码的 model 限定符按**域**归位（拆包后的唯一引用方式）。

背景：IDL 按域拆分后，每个域一个 Go 包 model/<域>（包名与域名逐字相同）。
手写代码必须按类型实际所属的域分别引用，不能再用统一的 model. 前缀。

本脚本做三件事（幂等，可反复跑）：
  1) 把代码里的 <旧限定符>.<Type> 改写成 <域>.<Type>
     （旧限定符 = 拆分前的 model、拆分初版的 kubuddy_<域>，以及目标形态 <域>）
  2) 把 import 里的旧 model 包换成对应的一组域包
  3) **处理两处同名打架**：
     · 域名与仓内 pkg/ 同名（auth / cluster / config / mcp）
       ⇒ 给仓内 pkg/ 那个起别名（pkgauth / pkgcluster…）
     · 域名被**局部变量**遮蔽（如 cluster := &clusters[i]）
       ⇒ 给域包起别名（model_cluster…），否则 cluster.X 会指向局部变量

⚠️ 「某个限定符是不是 model 包」由**它绑定到的 import 路径**判定，
   不是靠限定符名字猜 —— 域 auth 与 pkg/auth 同名，猜错就是改错文件。

⚠️ 两张掩码各司其职：
   · strip_go       —— 连字符串一起抹 ⇒ 用来判「这是不是 Go 限定符」
   · strip_comments —— 只抹注释     ⇒ 用来扫 import 行（路径得留着）

注释与字符串字面量里的限定符**不动**（那多半是 Java FQN，如
"cn.kuboard.model.KuboardResponse"，不是 Go 限定符）。

用法：
  python3 tools/migrate_model_imports.py            # 改写
  python3 tools/migrate_model_imports.py --check    # 只报不改（有残留 ⇒ 退出码 1）
"""
import re
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import dommap  # noqa: E402

ROOT = Path(__file__).resolve().parents[1]

MODULE = "github.com/yi-nology/kubuddy-service"
MODEL_IMPORT_PREFIX = MODULE + "/model/"

# 生成物目录：这些文件由 hz 每次重新生成，不归本脚本管
GENERATED_PREFIXES = (
    "model/",
    "biz/handler/",
    "router/",
)

# 组：1=缩进 2=别名（可空） 3=import 路径
IMPORT_RE = re.compile(
    r"(?m)^([ \t]*)(?:([A-Za-z_]\w*)[ \t]+)?\"([^\"]+)\"[ \t]*$"
)
QUAL_RE = re.compile(r"(?<![A-Za-z0-9_.])(\w+)\.([A-Za-z_]\w*)")
DQ = chr(34)

# 局部声明的形状（用来判断「域名是不是被局部变量遮蔽了」）
DECL_PATTERNS = [
    r"\b{0}\s*:=",
    r"\b{0}\s*,\s*[A-Za-z_]\w*\s*:=",
    r"\bvar\s+{0}\b",
    r"\bfunc\s+{0}\b",
    r"\(\s*{0}\s+[A-Za-z_*\[]",
    r",\s*{0}\s+[A-Za-z_*\[]",
    r"\bcase\s+{0}\s*:=",
    r"\b{0}\s+[A-Za-z_*\[]",
]


def strip_go(src):
    """把字符串字面量与注释替换成等长空格（保留换行）。

    长度与 src 完全一致 ⇒ 可以在 clean 上定位、在 src 上按同一偏移替换。
    """
    BQ = chr(96); SQ = chr(39); BS = chr(92); NL = chr(10)
    out = []
    i = 0
    n = len(src)
    while i < n:
        c = src[i]
        if c == "/" and i + 1 < n and src[i+1] == "/":
            j = src.find(NL, i)
            j = n if j < 0 else j
            out.append(" " * (j - i)); i = j
        elif c == "/" and i + 1 < n and src[i+1] == "*":
            j = src.find("*/", i + 2)
            j = n if j < 0 else j + 2
            seg = src[i:j]
            out.append("".join(ch if ch == NL else " " for ch in seg)); i = j
        elif c == DQ or c == BQ or c == SQ:
            j = i + 1
            while j < n:
                if src[j] == BS:
                    j += 2; continue
                if src[j] == c:
                    j += 1; break
                if src[j] == NL:
                    break
                j += 1
            seg = src[i:j]
            out.append("".join(ch if ch == NL else " " for ch in seg)); i = j
        else:
            out.append(c); i += 1
    return "".join(out)


def strip_comments(src):
    """**只**把注释替换成等长空格（字符串字面量内容保留）。

    import 路径本身就是字符串字面量 ⇒ 用 strip_go（连字符串一起抹）去扫
    import 会把路径抹成空格，限定符→路径的绑定关系就断了。
    """
    NL = chr(10)
    out = []
    i = 0
    n = len(src)
    while i < n:
        c = src[i]
        if c == "/" and i + 1 < n and src[i+1] == "/":
            j = src.find(NL, i)
            j = n if j < 0 else j
            out.append(" " * (j - i)); i = j
        elif c == "/" and i + 1 < n and src[i+1] == "*":
            j = src.find("*/", i + 2)
            j = n if j < 0 else j + 2
            seg = src[i:j]
            out.append("".join(ch if ch == NL else " " for ch in seg)); i = j
        else:
            out.append(c); i += 1
    return "".join(out)


def pkg_name_of(path: str) -> str:
    """import 路径末段 = 默认包名。"""
    last = path.rsplit("/", 1)[-1]
    return last[:-3] if last.endswith(".go") else last


def is_generated(rel: str) -> bool:
    return any(rel.startswith(p) for p in GENERATED_PREFIXES)


def candidate_files(root):
    out = []
    for base in ("biz", "pkg", "tools", "cmd", "test", "scripts"):
        p = root / base
        if not p.exists():
            continue
        for f in sorted(p.rglob("*.go")):
            rel = str(f.relative_to(root))
            if is_generated(rel):
                continue
            out.append(f)
    for f in sorted((root / "main.go").parent.glob("*.go")):
        rel = str(f.relative_to(root))
        if not is_generated(rel):
            out.append(f)
    return out


def scan_imports(text):
    """→ [(缩进, 别名或 None, 路径, 起始, 结束)]"""
    out = []
    for m in IMPORT_RE.finditer(strip_comments(text)):
        out.append((m.group(1), m.group(2), m.group(3), m.start(), m.end()))
    return out


def shadowed_domains(clean, candidates):
    """哪些候选名在**本文件里被局部声明**了（⇒ 会遮蔽同名包）。"""
    out = set()
    for d in candidates:
        for pat in DECL_PATTERNS:
            if re.search(pat.format(d), clean):
                out.add(d)
                break
    return out


def migrate_text(src, tds, legacy_quals, rel):
    """返回 (新文本, 用到的域集合, 错误信息)。"""
    clean = strip_go(src)

    # --- import 表：限定符 → 路径 ---
    imports = scan_imports(src)
    bound = {}
    for indent, alias, ipath, s, e in imports:
        bound.setdefault(alias or pkg_name_of(ipath), ipath)

    def is_model_qual(q):
        p = bound.get(q)
        if p is not None:
            return p.startswith(MODEL_IMPORT_PREFIX)
        # 没绑定任何 import ⇒ 只可能是拆分前那种「靠名字认」的写法
        return q in legacy_quals

    # --- model 引用 ---
    model_refs = []
    for m in QUAL_RE.finditer(clean):
        qual, typ = m.group(1), m.group(2)
        if not is_model_qual(qual):
            continue
        dom = tds.get(typ)
        if dom is None:
            continue
        model_refs.append((m.start(1), m.end(1), dom, typ))

    needed = sorted({d for _s, _e, d, _t in model_refs})
    if not needed:
        return src, set(), None

    # --- 打架 1：仓内有个包，它的**默认包名**就是某个域名 ---
    #
    # ⚠️ 判据必须是「import 路径的默认包名」，**不能**用「当前有效限定符」：
    #    用后者的话，第一趟把 pkg/cluster 改名成 pkgcluster，第二趟就看不出
    #    冲突了 ⇒ 域包限定符在两趟之间来回变 ⇒ 管线不可复现。
    same_name = {}
    for indent, alias, ipath, s, e in imports:
        if ipath.startswith(MODEL_IMPORT_PREFIX):
            continue
        nm = pkg_name_of(ipath)
        if nm in needed and nm not in same_name:
            same_name[nm] = (alias, ipath)

    # --- 打架 2：域名被局部变量遮蔽 ---
    shadowed = shadowed_domains(clean, needed)

    # 域包最终用的限定符：默认就是域名；被局部变量遮蔽时起别名
    model_alias = {}
    for d in needed:
        model_alias[d] = ("model_" + d) if d in shadowed else d

    # 仓内那个包要不要改名：只有当它**当前没有别名**、且域包要用裸域名时才冲突
    conflicts = {}
    for d in needed:
        if d not in same_name:
            continue
        alias, ipath = same_name[d]
        if alias is None and model_alias[d] == d:
            conflicts[d] = ipath
    pkg_alias = {d: "pkg" + d for d in conflicts}

    # --- 改写限定符（一次过：model 引用 + 被撞名的仓内 pkg 引用）---
    #
    # ⚠️ 偏移纪律：所有改写都基于**同一份原文**的偏移，必须**一次性**按
    #    偏移倒序应用。分两趟（先改限定符再改 import）会让 import 的偏移
    #    全部失效 —— 限定符长度变了（kubuddy_cluster → cluster），
    #    import 行还留在原地，就是「漏删旧 import + 插错位置」。
    import_ranges = [(s, e) for _i, _a, _p, s, e in imports]

    edits = []
    model_offsets = set()
    for s, e, dom, _t in model_refs:
        edits.append((s, e, model_alias[dom]))
        model_offsets.add(s)
    for m in QUAL_RE.finditer(clean):
        qual = m.group(1)
        if qual in pkg_alias and m.start(1) not in model_offsets:
            edits.append((m.start(1), m.end(1), pkg_alias[qual]))

    # import 行内部不改限定符（里面的 X.Y 是路径片段，不是 Go 限定符）
    edits = [ed for ed in edits
             if not any(rs <= ed[0] < re_ for rs, re_ in import_ranges)]

    out = src
    for s, e, repl in sorted(edits, key=lambda x: -x[0]):
        out = out[:s] + repl + out[e:]

    # --- 修 import ---
    # 限定符改写已经动过正文 ⇒ import 偏移要**重新扫描**。
    imps = scan_imports(out)

    # 1) 给被撞名的仓内 pkg/ import 起别名（保留缩进！）
    renames = []
    for indent, alias, ipath, s, e in imps:
        if alias is None and ipath in conflicts.values():
            d = [k for k, v in conflicts.items() if v == ipath][0]
            renames.append((s, e, indent + pkg_alias[d] + " " + DQ + ipath + DQ))
    for s, e, repl in sorted(renames, key=lambda x: -x[0]):
        out = out[:s] + repl + out[e:]

    # 2) 删掉旧 model import，并在第一处插入各域的新 import
    imps = scan_imports(out)
    model_lines = [(s, e) for _i, _a, p, s, e in imps if p.startswith(MODEL_IMPORT_PREFIX)]
    newlines = ""
    for d in needed:
        path = MODEL_IMPORT_PREFIX + d
        if model_alias[d] != d:
            newlines += "\t" + model_alias[d] + " " + DQ + path + DQ + "\n"
        else:
            newlines += "\t" + DQ + path + DQ + "\n"
    if model_lines:
        anchor = model_lines[0][0]
        for s, e in sorted(model_lines, key=lambda x: -x[0]):
            end = e
            if end < len(out) and out[end] == chr(10):
                end += 1
            out = out[:s] + out[end:]
        out = out[:anchor] + newlines + out[anchor:]
    else:
        anchor = None
        for _i, _a, ipath, s, e in scan_imports(out):
            if ipath.startswith(MODULE):
                anchor = s
                break
        if anchor is None:
            return src, set(), "%s：找不到可插入 import 的位置" % rel
        out = out[:anchor] + newlines + out[anchor:]

    return out, set(needed), None


def main():
    args = sys.argv[1:]
    check = "--check" in args
    tds = dommap.type_domains(ROOT)
    domains = dommap.domains(ROOT)
    if not tds:
        print("[migrate] 找不到生成物 model/<域>/ —— 先跑 hz 生成（tools/gen.sh）", file=sys.stderr)
        return 2
    # 旧限定符集合：拆分前的单体 model、拆分初版的 kubuddy_<域>，以及目标形态 <域>
    legacy_quals = {"model"} | {"kubuddy_" + d for d in domains} | set(domains)

    changed = []
    errors = []
    for f in candidate_files(ROOT):
        rel = str(f.relative_to(ROOT))
        src = f.read_text(encoding="utf-8")
        if MODEL_IMPORT_PREFIX not in src:
            continue
        new, used, err = migrate_text(src, tds, legacy_quals, rel)
        if err:
            errors.append(err)
            continue
        if new != src:
            changed.append((rel, sorted(used)))
            if not check:
                f.write_text(new, encoding="utf-8")
    for e in errors:
        print("[migrate] 错误 " + e, file=sys.stderr)
    if errors:
        return 1
    if check:
        if changed:
            for rel, used in changed:
                print("[migrate] 仍需改写 " + rel + " → " + ",".join(used))
            return 1
        print("[migrate] 无残留")
        return 0
    for rel, used in changed:
        print("[migrate] %s → %s" % (rel, ",".join(used)))
    print("[migrate] 改写 %d 个文件" % len(changed))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

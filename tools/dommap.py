#!/usr/bin/env python3
"""类型 → 域 的映射（ground truth = hz/thriftgo **生成的 Go model 包**）。

拆分 IDL 后每个域一个 Go 包（model/<域>，包名与目录同名）。
「某个类型属于哪个域」这件事必须从**生成物**读，而不是手抄 thriftgo 的
snake→Camel 命名规则 —— 规则抄歪了不会报错，只会让限定符指向不存在的包。

域的清单来自 **idl/*.thrift 的文件名**（= 上游 Java 包第 3 段），
每个域对应 model/<域>/<域>.go —— 三者一一对应，没有「猜」的余地。

映射的三个消费者：
  · tools/patch_handlers.py          —— handler 里的请求结构体限定成所在域的包
  · tools/migrate_model_imports.py   —— 手写代码的限定符按域归位
  · tools/patch_model.py             —— 修补生成模型的字段类型

⚠️ 本模块必须在 hz 生成之后使用（依赖 model/<域>/<域>.go 存在）。
"""
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]

IDL_GLOB = "idl/*.thrift"
PKG_RE = re.compile(r"^package\s+(\w+)", re.M)
TYPE_RE = re.compile(r"^type\s+([A-Za-z_]\w*)\s+struct\s*\{", re.M)


def domains(root=ROOT):
    """域清单 = idl/*.thrift 的文件名（去扩展名）。按字典序。"""
    out = []
    for path in sorted(root.glob(IDL_GLOB)):
        out.append(path.stem)
    return out


def packages(root=ROOT):
    """域 → Go 包名。model/<域>/<域>.go ⇒ {"<域>": "<域>"}

    包名**恒等于域名**（IDL 文件名即包名，因为 IDL 里没有 namespace 行）。
    """
    out = {}
    for d in domains(root):
        out[d] = d
    return out


def model_file(domain, root=ROOT):
    """域 → 生成物文件路径。"""
    return root / "model" / domain / (domain + ".go")


def type_domains(root=ROOT):
    """Go 类型名 → 域。

    同一个类型名出现在两个域里 = 生成器命名冲突 ⇒ 直接报错，
    不做「先到先得」的静默取舍（那种错会让限定符指向错的包，编译能过、行为错）。
    """
    out = {}
    for d in domains(root):
        path = model_file(d, root)
        if not path.exists():
            raise SystemExit("[dommap] 找不到生成物 %s —— 先跑 hz 生成（tools/gen.sh）" % path)
        text = path.read_text(encoding="utf-8")
        m = PKG_RE.search(text)
        if not m or m.group(1) != d:
            raise SystemExit("[dommap] %s 的包名是 %s，与域名 %s 不符" % (path, m.group(1) if m else "?", d))
        for t in TYPE_RE.findall(text):
            prev = out.get(t)
            if prev is not None and prev != d:
                raise SystemExit(
                    "[dommap] 类型名冲突：%s 同时出现在域 %s 与 %s" % (t, prev, d)
                )
            out[t] = d
    return out


def qualify(type_name, tds, pkgs):
    """类型名 → 带域限定的 Go 限定符（<域>.<Type>）。未知类型直接报错。"""
    dom = tds.get(type_name)
    if dom is None:
        raise SystemExit("[dommap] 未知类型：%s（不在任何 model/<域>/ 包里）" % type_name)
    return pkgs[dom] + "." + type_name


if __name__ == "__main__":
    import json
    import sys

    tds = type_domains()
    pkgs = packages()
    by_domain = {}
    for t, d in tds.items():
        by_domain.setdefault(d, []).append(t)
    if len(sys.argv) > 1 and sys.argv[1] == "--json":
        print(json.dumps({"packages": pkgs, "types": tds}, ensure_ascii=False, indent=2))
    else:
        for d in sorted(pkgs):
            print("%-16s pkg=%-16s types=%d" % (d, pkgs[d], len(by_domain.get(d, []))))
        print("合计 %d 个域 / %d 个类型" % (len(pkgs), len(tds)))

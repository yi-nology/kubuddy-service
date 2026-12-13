#!/usr/bin/env python3
# scripts/check-image-manifest.py —— 镜像清单自洽校验（issue #20 判据 2「可校验」）
#
# 校验 image-manifest.json 的字段是否自洽：
#   · image.tag == version（镜像 tag 与版本 tag **一一对应**）
#   · image.revision == commit（镜像内容与 git 提交一致）
#   · image.digest 以 sha256: 开头（不可变锚点，不是可变引用）
#   · image.repository 非空
#   · labels 里的 revision/version 与上面两项一致（OCI label 与 manifest 不能各说各话）
#
# 任一条不满足 ⇒ 退出 1 ⇒ 发布流水线判红（不让「tag 对不上镜像」悄悄发出去）。
from __future__ import annotations

import json
import re
import sys

DIGEST_RE = re.compile(r"^sha256:[0-9a-f]{64}$")


def fail(msg: str) -> None:
    print("✗ image-manifest 校验失败：" + msg)
    raise SystemExit(1)


def main() -> int:
    if len(sys.argv) != 2:
        print("用法：check-image-manifest.py <image-manifest.json>")
        return 2
    path = sys.argv[1]
    try:
        with open(path, encoding="utf-8") as fh:
            data = json.load(fh)
    except Exception as exc:
        fail(f"读不到 {path}（{exc}）")

    image = data.get("image")
    if not isinstance(image, dict):
        fail("缺 image 字段")

    tag = str(image.get("tag") or "")
    revision = str(image.get("revision") or "")
    digest = str(image.get("digest") or "")
    repository = str(image.get("repository") or "")
    version = str(data.get("version") or "")
    commit = str(data.get("commit") or "")

    if not tag.startswith("v"):
        fail(f"镜像 tag 形态不对：{tag!r}")
    if tag != version:
        fail(f"镜像 tag（{tag}）与版本 tag（{version}）不一致 ⇒ 不是一一对应")
    if not repository:
        fail("缺 image.repository")
    if not DIGEST_RE.match(digest):
        fail(f"digest 形态不对（应 sha256:<64 hex>）：{digest!r}")
    if not revision or not commit:
        fail("缺 revision/commit")
    if revision != commit:
        fail(f"镜像 revision（{revision}）与提交（{commit}）不一致")

    labels = image.get("labels") or {}
    if not isinstance(labels, dict):
        fail("image.labels 不是对象")
    label_rev = str(labels.get("org.opencontainers.image.revision") or "")
    label_ver = str(labels.get("org.opencontainers.image.version") or "")
    if label_rev != revision:
        fail(f"OCI label revision（{label_rev}）与 image.revision（{revision}）不一致")
    if label_ver != tag:
        fail(f"OCI label version（{label_ver}）与 image.tag（{tag}）不一致")

    print("✓ image-manifest 校验通过：tag=%s digest=%s repository=%s" % (tag, digest, repository))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

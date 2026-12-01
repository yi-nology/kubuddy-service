#!/usr/bin/env python3
"""本地类型名的品牌化规则（**单一真相源**）。

上游 Java 的类名带 Kuboard 前缀（KuboardUser / KuboardMetadata / KuboardPage /
KuboardProxyController …），**本地发射名**一律改用品牌 Kubuddy。

⚠️ 只改**本地名**。这些**上游名**保持原样 —— 它们是关于上游的事实：
   · IDL 里的溯源注释（`// cn.kuboard.auth.model.KuboardUser`）
   · routes.meta.json 的 `controller` 字段（上游控制器名）
   · 泛型包装类的检测（KuboardResponse / KuboardPage / KuboardContinuePage）
   · 上游校验签名串（`public cn.kuboard.model.KuboardResponse<...>`）

为什么单独成模块：生成器（gen_thrift_idl.py）与补丁脚本（patch_handlers.py）
必须用**同一条**规则。两边各写一份，早晚漂 —— 实测过一次：补丁脚本还用上游名
做键、生成器已改本地名 ⇒ 胶水层的整段改写被静默跳过（handler 退回 hz 原始形态，
绑定与错误语义全变）。规则只有一份，才谈得上「重跑流水线复现提交物」。
"""
import re

UPSTREAM_PREFIX = "Kuboard"
BRAND_PREFIX = "Kubuddy"


def local_type_name(name: str) -> str:
    """上游类名 → 本地类型名（Kuboard* → Kubuddy*）。

    只认「Kuboard + 大写/数字/下划线」这一形态：
      · `KuboardUser` → `KubuddyUser`（要改）
      · `XKuboard` → 不动（词中间，不是前缀）
      · 上游没有 Kubuddy* 类名 ⇒ 映射是单射，不会把两个类撞成一个
    """
    if not name:
        return name
    return re.sub(r"(?<![A-Za-z0-9])Kuboard(?=[A-Z0-9_])", "Kubuddy", name)

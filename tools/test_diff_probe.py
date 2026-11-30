#!/usr/bin/env python3
"""差分台**豁免规则**的判据测试。

为什么必须有它：豁免是差分台里最危险的东西 ——
  · 豁免写**宽**了 ⇒ 真实差异被静默吞掉（假绿，对打能力悄悄消失）；
  · 豁免写**窄**了 ⇒ 必然差异被报出（假红，每次差分都红）。
两者都不会自己暴露，只有靠**变异验证**才能发现：把豁免去掉，测试必须立刻变红。

所以本文件里每条「豁免生效」的断言都配一条「变异后必须报出」的断言 ——
后者保证前者不是空断言（不是「因为比较器坏了所以没差异」）。

只测规则、不测网络：构造合成 payload，直接调 diff_probe.diff。

用法：
    python3 tools/test_diff_probe.py
"""
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import diff_probe  # noqa: E402


def run_diff(a, b):
    """跑一次差分比对，返回差异列表。"""
    return diff_probe.diff(a, b)


# 样例版本号：判据只关心「两侧的值不同」这件事，**不关心具体是哪个版本**
# ⇒ 用示例值，且不随发版改动（否则每发一版都要改一遍测试数据）。
# 原版侧固定是上游基线形态（4 段），KuBuddy 侧是产品版本形态（3 段）。
SAMPLE_UPSTREAM = "v4.3.3.0"
SAMPLE_PRODUCT = "v0.9.9"


class PlatformVersionExemptionTest(unittest.TestCase):
    """platform.version：路径级豁免。

    原版（Java）报的是它的上游基线（4 段形态），KuBuddy 报自己的产品版本
    （3 段形态）⇒ 「本产品是另一个产品」这件事必然导致值不同 ⇒ 只能按
    **精确路径**豁免，不能按末段键名豁免（那会把全仓所有 version 键吞掉）。
    """

    ORIG = {"code": 0, "message": "success", "data": {"platform": {"version": SAMPLE_UPSTREAM}}}
    MINE = {"code": 0, "message": "success", "data": {"platform": {"version": SAMPLE_PRODUCT}}}

    def test_exempt_reports_no_diff(self):
        self.assertEqual([], run_diff(self.ORIG, self.MINE))

    def test_sensitive_to_the_rule(self):
        """变异验证：撤掉这条路径级豁免 ⇒ 必须报出差异。"""
        saved = diff_probe.PATH_EXEMPT_RE
        diff_probe.PATH_EXEMPT_RE = [
            rx for rx in saved if rx.pattern != r"^\.data\.platform\.version$"
        ]
        try:
            ds = run_diff(self.ORIG, self.MINE)
        finally:
            diff_probe.PATH_EXEMPT_RE = saved
        self.assertTrue(
            any(".data.platform.version" in d for d in ds),
            f"撤掉豁免后仍没报差异 ⇒ 断言无效: {ds}",
        )

    def test_sibling_field_still_compared(self):
        """同一对象里的**别的**字段仍要真比 ⇒ 豁免面不许外溢。"""
        orig = {"data": {"platform": {"version": SAMPLE_UPSTREAM, "cacheProvider": "memory"}}}
        mine = {"data": {"platform": {"version": SAMPLE_PRODUCT, "cacheProvider": "redis"}}}
        ds = run_diff(orig, mine)
        self.assertTrue(any("cacheProvider" in d for d in ds), ds)

    def test_version_key_elsewhere_not_exempt(self):
        """别处叫 version 的键仍要真比。

        这是「不许把 version 塞进 ENV_FIELDS」的判据：ENV_FIELDS 按**末段
        键名**匹配，加进去会把 resourceVersion 之类一起吞掉 ⇒ 豁免面失控。
        """
        orig = {"data": {"list": [{"metadata": {"version": "v1"}}]}}
        mine = {"data": {"list": [{"metadata": {"version": "v2"}}]}}
        ds = run_diff(orig, mine)
        self.assertTrue(any(".data.list[0].metadata.version" in d for d in ds), ds)


class BackupVersionKeyTest(unittest.TestCase):
    """备份导出的 metadata 版本键：原版 kuboardVersion → KuBuddy kubuddyVersion。

    两侧**键名都不同** ⇒ 各缺一个键 ⇒ 只能靠「存在性豁免」跳过；
    键名若哪天对上了，值也得豁免（值语义不同：上游基线 vs 产品版本）。
    """

    ORIG = {"data": {"metadata": {"name": "x", "kuboardVersion": SAMPLE_UPSTREAM}}}
    MINE = {"data": {"metadata": {"name": "x", "kubuddyVersion": SAMPLE_PRODUCT}}}

    def test_key_rename_reports_no_diff(self):
        self.assertEqual([], run_diff(self.ORIG, self.MINE))

    def test_sensitive_to_the_rule(self):
        """变异验证：撤掉存在性豁免 ⇒ 必须报出差异。"""
        saved = diff_probe.PRESENCE_EXEMPT_KEYS
        diff_probe.PRESENCE_EXEMPT_KEYS = {
            k for k in saved if k not in ("kuboardVersion", "kubuddyVersion")
        }
        try:
            ds = run_diff(self.ORIG, self.MINE)
        finally:
            diff_probe.PRESENCE_EXEMPT_KEYS = saved
        self.assertTrue(ds, f"撤掉豁免后仍没报差异 ⇒ 断言无效: {ds}")

    def test_same_key_value_diff_exempt(self):
        """键名对上了，值仍要豁免（值语义不同：上游基线 vs 产品版本）。"""
        orig = {"data": {"metadata": {"kubuddyVersion": SAMPLE_PRODUCT}}}
        mine = {"data": {"metadata": {"kubuddyVersion": "v9.9.9"}}}
        self.assertEqual([], run_diff(orig, mine))

    def test_other_presence_diff_still_reported(self):
        """别的键单侧多出，仍要报出 ⇒ 存在性豁免不许外溢。"""
        orig = {"data": {"metadata": {"name": "x"}}}
        mine = {"data": {"metadata": {"name": "x", "extraKey": "y"}}}
        ds = run_diff(orig, mine)
        self.assertTrue(any("extraKey" in d for d in ds), ds)

    def test_product_version_no_longer_exempt(self):
        """platform.productVersion 已从响应里删掉 ⇒ 存在性豁免也撤了。

        若哪天复刻侧又冒出这个键，差分台必须报出来（否则就是悄悄的假绿）。
        """
        orig = {"data": {"platform": {"version": SAMPLE_UPSTREAM}}}
        mine = {"data": {"platform": {"version": SAMPLE_PRODUCT, "productVersion": SAMPLE_PRODUCT}}}
        ds = run_diff(orig, mine)
        self.assertTrue(any("productVersion" in d for d in ds), ds)


if __name__ == "__main__":
    unittest.main(verbosity=2)

#!/usr/bin/env python3
"""把生成胶水层里的 body 绑定改成「宽松绑定」（对齐原版 Jackson 语义）。

背景（2026-11-29 实测，ISSUE-077）：

  hz 的 c.BindAndValidate 与原版 Spring/Jackson 有两处语义差：

  ① Content-Type 是 application/*+json（非 application/json）时，hz 的绑定
     **不读 body**（hertz binding/default.go:264-280 只认 MIMEApplicationJSON）
     ⇒ 复刻侧拿不到任何字段 ⇒ 400 "Invalid request content."；
     原版 Jackson 支持任意 *+json ⇒ 200。
  ② Jackson 的 StringDeserializer **允许标量强转**（number/boolean ⇒ 字符串），
     hz 的 JSON 解码是严格的 ⇒ 400 "Failed to read request"；原版 200。

  ⇒ 本脚本把绑定调用换成 service.BindLoose（biz/service/bind_loose.go），
    它在绑定前做两件事：把 *+json 的 CT 临时改成 application/json、
    按目标结构体的字段类型把 body 里的标量改写成字符串，绑完还原。

  ⚠️ CD 域两个端点与两个列表体端点**刻意不绑**（它们的解析语义由 service 层
    按原版顺序接管，见 tools/fix_cd_bind.py 与 tools/fix_list_body.py），
    本脚本只替换确实存在绑定调用的 handler。

幂等：重跑结果一致（已是目标形态则不改）。
"""
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
HANDLER_DIR = ROOT / "biz" / "handler"

OLD = "\terr = c.BindAndValidate(&req)\n"
NEW = "\terr = service.BindLoose(c, &req)\n"

changed_files = 0
changed_spots = 0

for f in sorted(HANDLER_DIR.rglob("*.go")):
    text = f.read_text(encoding="utf-8")
    if OLD not in text:
        continue
    new_text = text.replace(OLD, NEW)
    changed_spots += text.count(OLD)
    # service 必须被 import（patch_handlers.py 已加过；这里兜底）
    if "service." in new_text and '"github.com/kuboard/kubuddy/biz/service"' not in new_text:
        new_text = new_text.replace(
            '\t"github.com/cloudwego/hertz/pkg/app"',
            '\t"github.com/cloudwego/hertz/pkg/app"\n'
            '\t"github.com/kuboard/kubuddy/biz/service"',
            1,
        )
    if new_text != text:
        f.write_text(new_text, encoding="utf-8")
        changed_files += 1

print("宽松绑定改写 %d 处，覆盖 %d 个文件" % (changed_spots, changed_files))

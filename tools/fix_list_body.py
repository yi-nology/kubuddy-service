#!/usr/bin/env python3
"""把「列表体」端点的胶水层改成不绑结构体（原版 @RequestBody List<T>）。

背景（2026-11-29 实测）：

  原版 Spring 签名是 createGroupRole(@Valid @RequestBody List<KuboardGroupRoleCreate>)
  ⇒ body 是**顶层 JSON 数组**；hz 生成的 req 结构体把整个列表包进 Body 字段，
  而 hz 的结构体绑定（preBindBody → json.Unmarshal(body, struct)）会把顶层数组
  当对象解析 ⇒ **恒失败** ⇒ 复刻侧这两个端点任何请求都是 400 "Failed to read request"
  （即「用户加入用户组」「用户组绑定角色」两条授权写路径在复刻里完全不可用）。

本脚本把这两个 handler 改成「不绑结构体，解析与 @Valid 语义全交给 service 层」
（service 层按原版 Jackson/Spring 语义实现：biz/service/auth_list_body.go）。

幂等：重跑结果一致（已是目标形态则不改）。
"""
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
HANDLER_DIR = ROOT / "biz" / "handler"

# Go 函数名 → (req 结构体, 派发 key, 原版 DTO 类型)
TARGETS = {
    "GroupRoleControllerCreateGroupRole": (
        "model.GroupRoleControllerCreateGroupRoleReq",
        "GroupRoleController.createGroupRole", "KubuddyGroupRoleCreate"),
    "UserGroupControllerCreateUserGroup": (
        "model.UserGroupControllerCreateUserGroupReq",
        "UserGroupController.createUserGroup", "KubuddyUserGroupCreate"),
}

BODY_TMPL = """\t// 原版 @RequestBody List<{dto}> ⇒ body 是**顶层 JSON 数组**。
\t// hz 的结构体绑定会把顶层数组当对象解 ⇒ 恒失败 ⇒ 这里不绑结构体；
\t// 解析与 @Valid 语义（400 + KuboardResponse 信封）全交给 service 层。
\tservice.Invoke(ctx, c, "{key}", &{req}{{}})
"""


def func_end(text: str, start: int) -> int:
    """返回函数体闭合大括号之后的下标（按大括号配平，不靠固定缩进）。"""
    depth = 0
    i = start
    while i < len(text):
        ch = text[i]
        if ch == "{":
            depth += 1
        elif ch == "}":
            depth -= 1
            if depth == 0:
                return i + 1
        i += 1
    raise SystemExit("function end not found")


def patch(path: Path) -> int:
    original = path.read_text(encoding="utf-8")
    text = original
    changed = 0
    for func, (req, key, dto) in TARGETS.items():
        marker = "func %s(ctx context.Context, c *app.RequestContext) {" % func
        if marker not in text:
            continue
        start = text.index(marker)
        end = func_end(text, start)
        body = BODY_TMPL.format(req=req, key=key, dto=dto)
        new_text = text[:start] + marker + "\n" + body + "}" + text[end:]
        if new_text != text:
            text = new_text
            changed += 1
    # import 收拾：problem 不再被引用 ⇒ 移除；service 必须存在
    if "problem." not in text and '"github.com/kuboard/kubuddy/pkg/problem"' in text:
        text = text.replace('\t"github.com/kuboard/kubuddy/pkg/problem"\n', "", 1)
    if "service." in text and '"github.com/kuboard/kubuddy/biz/service"' not in text:
        text = text.replace('\t"github.com/cloudwego/hertz/pkg/app"',
                            '\t"github.com/cloudwego/hertz/pkg/app"\n'
                            '\t"github.com/kuboard/kubuddy/biz/service"', 1)
    if text != original:
        path.write_text(text, encoding="utf-8")
    return changed


def main() -> int:
    total = 0
    for f in sorted(HANDLER_DIR.rglob("*.go")):
        total += patch(f)
    print("列表体 handler 改写 %d 处" % total)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

#!/usr/bin/env python3
"""把 hz 生成的 handler 胶水层改写成**最终形态**（单趟产出）。

⚠️ 为什么改成单趟（2026-11-29 第十一轮）：
   原来的链条是「patch_handlers → fix_bind_error → fix_cd_bind →
   fix_bind_loose → fix_query_params → fix_list_body」六个脚本**接力改写**，
   每个脚本只认自己上一棒留下的形态 ⇒ 任何一棒的形态漂移，
   后面几棒会改不动或改坏（实测出过 1476 处重复块把生成物写坏）。
   单趟产出只有一个真相：函数体由本脚本一次性写全。

产出的函数体形态（普通路由）：

    func Xxx(ctx context.Context, c *app.RequestContext) {
        var err error
        var req kubuddy_<domain>.XxxReq
        err = service.BindLoose(c, &req)
        if err != nil {
            // query 参数类型转换失败 ⇒ 400 ProblemDetail（ISSUE-082）
            if qe, ok := problem.AsQueryConvertError(err); ok { ... }
            // body 形态/类型不可绑定 ⇒ 400 ProblemDetail（ISSUE-053）
            problem.BadRequest(c, "Failed to read request")
            return
        }
        // 必填 query 缺失 ⇒ 400 ProblemDetail（ISSUE-083：空串也算缺失）
        for _, name := range []string{"x"} {
            if service.QueryParamMissing(c, "Ctrl.method", name) { ... }
        }
        service.Invoke(ctx, c, "Ctrl.method", &req)
    }

两个特例（不绑结构体，语义由 service 层按原版顺序接管）：
  · CD 域两个端点（AuditFilter + 消息转换器 CT 门 + Jackson 解析的顺序）
  · @RequestBody List<T> 两个端点（body 是顶层 JSON 数组）

用法：python3 tools/patch_handlers.py <handler_dir> <routes.meta.json>
"""
import json
import re
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import brandname  # noqa: E402  命名规则的单一真相源（与 gen_thrift_idl.py 共用）
import dommap  # noqa: E402

ROOT = Path(__file__).resolve().parents[1]

FUNC_RE = re.compile(
    r"^func (?P<name>\w+)\(ctx context\.Context, c \*app\.RequestContext\) \{$", re.M
)
# 限定符随域而变（model → kubuddy_<domain>）⇒ 这里不写死包名，只取**类型名**；
# 限定符由 tools/dommap.py 从**生成物**（model/<域>/）反查 —— ground truth，
# 不靠「handler 目录名 == 域」这种间接推断。
REQ_RE = re.compile(r"^\s*var req (?P<pkg>\w+)\.(?P<type>\w+)$", re.M)

NL = chr(10)
TAB = chr(9)
Q = chr(34)

# 这里只记**类型名**：限定符（kubuddy_<domain>）由本脚本按 handler 目录补上
CD_TARGETS = {
    "CdControllerUpdateImageTag": (
        "CdControllerUpdateImageTagReq",
        "CdController.updateImageTag"),
    "CdControllerRestartWorkload": (
        "CdControllerRestartWorkloadReq",
        "CdController.restartWorkload"),
}

LIST_TARGETS = {
    "GroupRoleControllerCreateGroupRole": (
        "GroupRoleControllerCreateGroupRoleReq",
        "GroupRoleController.createGroupRole",
        "KubuddyGroupRoleCreate"),
    "UserGroupControllerCreateUserGroup": (
        "UserGroupControllerCreateUserGroupReq",
        "UserGroupController.createUserGroup",
        "KubuddyUserGroupCreate"),
}

CD_BODY = (
    TAB + "// 原版顺序：AuditFilter（先读体，读体失败/缺字段 ⇒ 500 白标）" + NL +
    TAB + "// → 消息转换器 CT 门（415）→ Jackson 解析（400 Failed to read request）。" + NL +
    TAB + "// hz 的结构体绑定只认 application/json，且会抢在审计之前报错" + NL +
    TAB + "// ⇒ 这里不绑结构体；三段顺序由 service 层（biz/service/cd.go）按原版实现。" + NL +
    TAB + "service.Invoke(ctx, c, KEY, &REQ{})" + NL
)

LIST_BODY = (
    TAB + "// 原版 @RequestBody List<DTO> ⇒ body 是**顶层 JSON 数组**。" + NL +
    TAB + "// hz 的结构体绑定会把顶层数组当对象解 ⇒ 恒失败 ⇒ 这里不绑结构体；" + NL +
    TAB + "// 解析与 @Valid 语义（400 + KuboardResponse 信封）全交给 service 层。" + NL +
    TAB + "service.Invoke(ctx, c, KEY, &REQ{})" + NL
)

ERR_BLOCK = (
    TAB + "if err != nil {" + NL +
    TAB + TAB + "// query 参数类型转换失败 ⇒ 原版 MethodArgumentTypeMismatchException" + NL +
    TAB + TAB + "// ⇒ 400 ProblemDetail detail=Failed to convert 'x' with value: 'y'" + NL +
    TAB + TAB + "//（ISSUE-082 实测）" + NL +
    TAB + TAB + "if qe, ok := problem.AsQueryConvertError(err); ok {" + NL +
    TAB + TAB + TAB + "problem.BadRequest(c, qe.Detail)" + NL +
    TAB + TAB + TAB + "return" + NL +
    TAB + TAB + "}" + NL +
    TAB + TAB + "// body 形态/类型不可绑定 ⇒ 原版 HttpMessageNotReadableException ⇒" + NL +
    TAB + TAB + "// 400 ProblemDetail detail=Failed to read request（ISSUE-053 实测）" + NL +
    TAB + TAB + "problem.BadRequest(c, " + Q + "Failed to read request" + Q + ")" + NL +
    TAB + "return" + NL +
    TAB + "}" + NL
)


def go_name(controller, java_method):
    if not java_method:
        return controller
    return controller + java_method[0].upper() + java_method[1:]


def build_key_map(meta_path):
    meta = json.loads(meta_path.read_text(encoding="utf-8"))
    out = {}
    for r in meta["routes"]:
        # ⚠️ routes.meta.json 里记的是**上游**控制器名，而生成出来的函数名是
        #    **本地**名（IDL 的 service 名已品牌化）⇒ 两边都要过同一条规则，
        #    否则 keymap 匹配不上生成函数 ⇒ 整段改写被静默跳过
        #    （handler 退回 hz 原始形态：绑定与错误语义全变）。
        ctrl = brandname.local_type_name(r["controller"])
        name = go_name(ctrl, r["java_method"])
        out[name] = {
            "key": ctrl + "." + r["java_method"],
            "required_query": r.get("required_query") or [],
        }
    return out


def func_body_end(text, start):
    depth = 0
    i = start
    while i < len(text):
        c = text[i]
        if c == "{":
            depth += 1
        elif c == "}":
            depth -= 1
            if depth == 0:
                return i + 1
        i += 1
    return len(text)


def missing_block(required, key):
    if not required:
        return ""
    names = ", ".join(Q + r + Q for r in required)
    return (
        TAB + "for _, name := range []string{" + names + "} {" + NL +
        TAB + TAB + "// ISSUE-083：原版把「必填参数给空串」也判成 missing" + NL +
        TAB + TAB + "//（?type= ⇒ Required parameter 'type' is not present.），" + NL +
        TAB + TAB + "// 但 List<String> 参数的空串 ⇒ 空列表（不是 missing）。" + NL +
        TAB + TAB + "if service.QueryParamMissing(c, " + Q + key + Q + ", name) {" + NL +
        TAB + TAB + TAB + "problem.MissingParameter(c, name)" + NL +
        TAB + TAB + TAB + "return" + NL +
        TAB + TAB + "}" + NL +
        TAB + "}" + NL +
        NL
    )


def canonical_func(name, req_type, key, required):
    return (
        "func " + name + "(ctx context.Context, c *app.RequestContext) {" + NL +
        TAB + "var err error" + NL +
        TAB + "var req " + req_type + NL +
        TAB + "err = service.BindLoose(c, &req)" + NL +
        ERR_BLOCK +
        missing_block(required, key) +
        TAB + "service.Invoke(ctx, c, " + Q + key + Q + ", &req)" + NL +
        "}" + NL
    )


def patch_file(path, keymap, tds, pkgs):
    text = path.read_text(encoding="utf-8")
    out = []
    pos = 0
    patched = 0
    for m in list(FUNC_RE.finditer(text)):
        if m.start() < pos:
            continue
        out.append(text[pos:m.start()])
        name = m.group("name")
        end = func_body_end(text, m.end() - 1)
        body = text[m.start():end]
        req_m = REQ_RE.search(body)
        info = keymap.get(name)
        if req_m is None or info is None:
            out.append(body)
            pos = end
            continue
        req_type = dommap.qualify(req_m.group("type"), tds, pkgs)
        if name in CD_TARGETS:
            bare, key = CD_TARGETS[name]
            req_type = dommap.qualify(bare, tds, pkgs)
            new_body = CD_BODY.replace("KEY", Q + key + Q).replace("REQ", req_type)
            new_body = "func " + name + "(ctx context.Context, c *app.RequestContext) {" + NL + new_body + "}" + NL
        elif name in LIST_TARGETS:
            bare, key, dto = LIST_TARGETS[name]
            req_type = dommap.qualify(bare, tds, pkgs)
            dto_q = dommap.qualify(dto, tds, pkgs)
            new_body = LIST_BODY.replace("KEY", Q + key + Q).replace("REQ", req_type).replace("DTO", dto_q)
            new_body = "func " + name + "(ctx context.Context, c *app.RequestContext) {" + NL + new_body + "}" + NL
        else:
            key = info["key"]
            new_body = canonical_func(name, req_type, key, info["required_query"])
        out.append(new_body)
        pos = end
        patched += 1
    out.append(text[pos:])
    new_text = "".join(out)
    if new_text != text:
        path.write_text(new_text, encoding="utf-8")
    return patched


def main():
    if len(sys.argv) < 3:
        print("用法: patch_handlers.py <handler_dir> <routes.meta.json>", file=sys.stderr)
        return 2
    handler_dir = Path(sys.argv[1])
    keymap = build_key_map(Path(sys.argv[2]))
    # 域 → 包名的真相源是**生成物**（model/<域>/），不是 handler 目录名
    tds = dommap.type_domains(ROOT)
    pkgs = dommap.packages(ROOT)
    if not tds:
        print("[patch_handlers] 找不到生成物 model/<域>/ —— 先跑 hz 生成", file=sys.stderr)
        return 2
    total = 0
    files = 0
    for path in sorted(handler_dir.rglob("*.go")):
        n = patch_file(path, keymap, tds, pkgs)
        if n:
            files += 1
            total += n
    print("改写 %d 处，覆盖 %d 个文件" % (total, files))
    return 0


if __name__ == "__main__":
    sys.exit(main())

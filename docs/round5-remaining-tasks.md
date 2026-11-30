# 第五轮深度复刻 · 未完成任务清单

> 生成时间：2026-11-06 00:15
> 当前状态：66 页平均 **97.61%**（目标 99%，还差约 60 分残差）
> 已完成基线：93.7% → 97.61%（数据：/tmp/fe_report/results.json，基线备份 results.baseline937.json.bak）

## 一、主线任务

| # | 任务 | 状态 | 说明 |
|---|------|------|------|
| 1 | 最终全量 dump 达到 ≥99% | 🔄 进行中 | 现 97.61%，需残差修复后复测 |
| 2 | 残差分析与二次修复迭代 | ⏳ 待做 | 见第二节残差清单 |
| 3 | 抓 orig SPA 通知面板真实网络请求 | ⏳ 待做 | 验证待办计数/事件查询与 orig 完全同源 |
| 4 | 回归：168 API diff + 819 SPA golden | ⏳ 待做 | 前端大改后必须回归，防 SPA 契约破坏 |
| 5 | 更新记忆 + 重新生成前端一致性报告 | ⏳ 待做 | `tools/gen_fe_report.py` 用新 results.json 再生成 |

## 二、残差页清单（低→高）

| 分数 | 页面 | 已知根因 |
|------|------|----------|
| 70% | /k8s/resource-map | orig 侧渲染失败态（o=10「无可访问的集群」）——完整 localStorage 注入后仍复现，注入方案未生效 |
| 86% | pod log | xterm 已部署但 orig 是**活日志流**（隧道时序差异），mine 是一次性 text；结构性残差，需流式拉取 |
| 91% | /home/index | 活数据事件计数/时间戳 + 标签 7 字符截断未修 |
| 93% | /profile/mfa | 恢复码区域 mine 多渲染（enroll 态数据差异） |
| 94% | helm upgrade | 错误横幅分段形态残差 |
| 94% | cluster/modify-version | CRD 侧栏 mine 多渲染（orig 缓存为空的数据态差异） |
| 95% | helm rollback | 余 ~10 段 chrome 细节 |
| 95% | helm marketplace/list | 余 ~10 段（unknown 状态值、列设置等） |
| 95% | auth/users/:uid | 余 ~10 段错误面板细节 |
| 95% | k8s/api/events | 活数据计数（事件数/时间戳必然不同） |
| 96% | cluster addon 详情 | 待分析 |

## 三、已知未收尾的工程细节

1. **fe_full_dump.mjs 的 orig 注入仍不完整**（本轮最大阻塞项）：
   - resource-map 复测 o=10 说明 `kuboard-auth-desicion-map` + `kuboard-user` 注入没让 orig 起飞成功
   - 对比 UI 登录抓到的值（/tmp/r5_orig_localstorage.json）可能有时序/字段差异
   - 备选方案：放弃 fetch 登录注入，改回 UI 登录流程 + 随机 XFF 限流退避（65s）
2. **mine 菜单 apiextensions 节点 7 children vs orig 1**：后端 CRD 缓存数据态差异（mine 行为更完整），已记录未修
3. **home 资源计数 SVG 柱状图标签 `slice(0,7)` 截断**未改（mine「namespa/deploym」vs orig 全词）
4. dump 工具方法论坑（已踩实，复用时注意）：
   - 重试阈值勿设 220（orig 正常壳页 190-210 段会误伤）
   - 登录限流按 X-Forwarded-For IP 计，浏览器反复登录会打爆 127.0.0.1 窗口（429 停在登录页）
   - orig 侧 token 存 `kuboard-user`（完整 JSON 含 userInfo），mine 侧存 `kuboard-token`

## 四、本轮已完成（供上下文）

- dump 工具：会话复用 + 过期重登录 + 每侧动态探测 uid（修复 UID 错位导致的 orig 全线 404 假差异）
- layout 通知面板真实化：待办计数 API、密码提示数据驱动、路径分段文本节点、badge 绑定真实数
- 实装 10 个 stub 页：profile / systemconfigs / GroupPage / RolePage / UserPage / export / helm rollback·events·marketplace×3 / agent-change-plans
- 新组件：errctx.ts + ApiErrorPanel.vue（错误信息面板，TRACE ID=响应头 Kb-Request-Id）+ ClusterPickerChrome.vue
- 对齐：nodes / releases / api-events 工具栏列头、mfa 恢复码区、upgrade 编辑器主题
- pod log 接入真 xterm + 真日志（已部署）

## 五、建议继续顺序

1. 修注入（或改回 UI 登录）让 orig resource-map 真跑起来 → 单页复测
2. 修 home 标签截断、marketplace/rollback 等 ≤10 段 chrome 细节
3. 部署 → 全量复测 → 看 ≥99% 缺口
4. 回归 168 API diff（`cd kuboard-go && ./tools/diff.sh`）+ 819 SPA golden
5. `tools/gen_fe_report.py` 再生成报告 + 更新记忆文件

## 关键文件路径

- dump 工具：`kuboard-web/tools/fe_full_dump.mjs`
- 结果数据：`/tmp/fe_report/results.json`（备份：results.v4round4.json.bak、results.baseline937.json.bak）
- 报告生成：`kuboard-web/tools/gen_fe_report.py` → `kuboard-go/docs/前端一致性报告.html`
- 部署：`kuboard-web/tools/deploy_to_go.sh`；后端重启需 `SERVER_PORT=19090`（conf/config.yaml 写死 9090）
- 回归：`kuboard-go/tools/diff.sh`；SPA：`tools/probe/probe_spa_contract.py`
- orig localStorage 真值：`/tmp/r5_orig_localstorage.json`

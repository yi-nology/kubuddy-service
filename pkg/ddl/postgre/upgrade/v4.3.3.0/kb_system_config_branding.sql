-- kb_system_config.ConfigBranding：产品名 Kuboard -> KuBuddy（项目改名）。
--
-- PostgreSQL 版：value 是 TEXT 而非 JSON 类型 ⇒ 用 replace() 做字面替换。
-- 只替换 title 字段值 "Kuboard"（带引号），避免误伤其它同名字符串。
--
-- 幂等：重复执行结果相同（第二次匹配不到）。
-- 只动 title：foot（站点地址 https://kuboard.cn）指向原版站点，保留。

UPDATE kb_system_config
SET value = replace(value, '"title":"Kuboard"', '"title":"KuBuddy"')
WHERE name = 'ConfigBranding'
  AND value LIKE '%"title":"Kuboard"%';

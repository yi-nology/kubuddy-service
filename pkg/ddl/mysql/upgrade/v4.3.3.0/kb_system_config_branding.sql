-- kb_system_config.ConfigBranding：产品名 Kuboard -> KuBuddy（项目改名）。
--
-- 背景：品牌配置存在**库里**（install/2-init-data.sql 写入的 ConfigBranding 行），
-- 不是代码默认值 ⇒ 只改 pkg/sysconf 的 DefaultBranding 不影响存量环境。
-- 本脚本把存量行里的 title 改成新品牌名。
--
-- 幂等：只替换 title 字段的值，重复执行结果相同。
-- 只动 title：foot（站点地址 https://kuboard.cn）指向原版站点，保留；
-- favicon / productName 不变。

UPDATE kb_system_config
SET value = JSON_SET(value, '$.title', 'KuBuddy')
WHERE name = 'ConfigBranding'
  AND JSON_EXTRACT(value, '$.title') = 'Kuboard';

#!/usr/bin/env python3
"""把原版库（kuboard_orig）的访问密钥测试数据同步到复刻库（kuboard）。

差分台对打时，两边读的是**不同数据库**（原版连 kuboard_orig、复刻连 kuboard），
数据不一致会产生「看似代码差异、实为数据差异」的假差异。

本脚本只同步**只读对比用**的数据表，且以原版库为准（它是黄金标准）。
同步方向：kuboard_orig → kuboard。

用法：python3 tools/sync_test_data.py
"""
import subprocess
import sys

# --default-character-set=utf8mb4 必带：否则 docker exec 里 mysql 客户端按 latin1 写入，中文变 ????
MYSQL = ["docker", "exec", "kb-ddl-test-mysql", "mysql", "--default-character-set=utf8mb4", "-uroot", "-pkuboard"]
SRC = "kuboard_orig"
DST = "kuboard"

# 只同步「原版有数据、复刻没有」的表（测试夹具，不动业务数据）
# kb_system_config：ConfigLogin.enableMfa 等配置项以原版库为准（并行会话改配置会产生假差异）
# kb_cluster：集群行以原版库为准（apiServerSkipVerifyHostname 等字段被并行会话改动过）
TABLES = ["kb_u_key_secret", "kb_system_config", "kb_cluster"]


def sql(query, db=None):
    cmd = MYSQL[:]
    if db:
        cmd = cmd + ["-D", db]
    cmd = cmd + ["-e", query]
    r = subprocess.run(cmd, capture_output=True, text=True)
    err = r.stderr.strip()
    if err and "Using a password" not in err:
        print(err, file=sys.stderr)
    return r.stdout


def columns(db, table):
    # ⚠️ 用 information_schema 时不要带 -D（否则 TABLE_SCHEMA 过滤会被当前库覆盖）
    out = sql(
        "SELECT COLUMN_NAME FROM information_schema.COLUMNS "
        f"WHERE TABLE_SCHEMA='{db}' AND TABLE_NAME='{table}' ORDER BY ORDINAL_POSITION;"
    )
    return [c.strip() for c in out.strip().split("\n") if c.strip() and c.strip() != "COLUMN_NAME"]


def mysql_unescape(v):
    """还原 mysql --batch 输出的转义（\0 \n \t \\）。

    ⚠️ mysql 客户端会把数据里的反斜杠转义成 \\、换行转义成 \\n 等。
    之前直接拿转义后的输出再做 SQL 字符串转义 ⇒ 数据里的 \\n（如 ConfigAuthToken
    的 JWT 私钥 PEM 换行）变成 \\\\n 写进库 ⇒ 私钥不是合法 PEM、签发令牌失败。
    必须先反转义回原始字节，再做 SQL 字符串转义。
    """
    mapping = {"0": "\0", "n": "\n", "t": "\t", "\\": "\\"}
    out, i = [], 0
    while i < len(v):
        if v[i] == "\\" and i + 1 < len(v) and v[i + 1] in mapping:
            out.append(mapping[v[i + 1]])
            i += 2
        else:
            out.append(v[i])
            i += 1
    return "".join(out)


def main():
    for t in TABLES:
        cols = columns(SRC, t)
        if not cols:
            print(f"# {t}: 源表不存在或无列，跳过")
            continue
        # 目标库建同构表（若不存在）：用 CREATE TABLE ... LIKE
        sql(f"CREATE TABLE IF NOT EXISTS {DST}.{t} LIKE {SRC}.{t};", db=DST)
        collist = ", ".join(f"`{c}`" for c in cols)
        rows = sql(f"SELECT {collist} FROM {t};", db=SRC).strip()
        if not rows:
            print(f"# {t}: 源表无数据")
            continue
        sql(f"DELETE FROM {t};", db=DST)
        n_rows = 0
        for line in rows.split("\n")[1:]:  # [1:] 跳过列名表头
            vals = []
            for v in line.split("\t"):
                if v == "NULL":
                    vals.append("NULL")
                else:
                    v = mysql_unescape(v)
                    vals.append("'" + v.replace("\\", "\\\\").replace("'", "''") + "'")
            sql(f"INSERT INTO {t} ({collist}) VALUES ({', '.join(vals)});", db=DST)
            n_rows += 1
        n = sql(f"SELECT COUNT(*) FROM {t};", db=DST).strip().split("\n")[-1]
        print(f"# {t}: 已同步 {n} 行（源 {n_rows} 行）")


if __name__ == "__main__":
    main()

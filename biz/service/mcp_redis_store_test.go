package service

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/redis/go-redis/v9"
)

// startFakeRedis 起一个最小 RESP2 服务端（只支持 PING/SET/GET/EXISTS/DEL），
// 用于验证 MCP 会话共享存储不依赖真实 Redis。
func startFakeRedis(t *testing.T) *redis.Client {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var mu sync.Mutex
	kv := map[string]string{}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				r := bufio.NewReader(conn)
				for {
					args, err := readFakeRESP(r)
					if err != nil {
						return
					}
					if len(args) == 0 {
						continue
					}
					cmd := strings.ToUpper(args[0])
					mu.Lock()
					var reply string
					switch cmd {
					case "HELLO":
						reply = "-ERR unknown command 'HELLO'\r\n"
					case "PING":
						reply = "+PONG\r\n"
					case "SET":
						if len(args) >= 3 {
							kv[args[1]] = args[2]
						}
						reply = "+OK\r\n"
					case "GET":
						if v, ok := kv[args[1]]; ok {
							reply = fmt.Sprintf("$%d\r\n%s\r\n", len(v), v)
						} else {
							reply = "$-1\r\n"
						}
					case "EXISTS":
						n := 0
						for _, k := range args[1:] {
							if _, ok := kv[k]; ok {
								n++
							}
						}
						reply = fmt.Sprintf(":%d\r\n", n)
					case "DEL":
						n := 0
						for _, k := range args[1:] {
							if _, ok := kv[k]; ok {
								delete(kv, k)
								n++
							}
						}
						reply = fmt.Sprintf(":%d\r\n", n)
					default:
						reply = "+OK\r\n"
					}
					mu.Unlock()
					if _, err := conn.Write([]byte(reply)); err != nil {
						return
					}
				}
			}(c)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	rdb := redis.NewClient(&redis.Options{Addr: ln.Addr().String(), Protocol: 2, DisableIdentity: true})
	t.Cleanup(func() { _ = rdb.Close() })
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("fake redis ping: %v", err)
	}
	return rdb
}

func readFakeRESP(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, "*") {
		return nil, fmt.Errorf("bad resp line %q", line)
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for range n {
		lenLine, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		lenLine = strings.TrimRight(lenLine, "\r\n")
		if !strings.HasPrefix(lenLine, "$") {
			return nil, fmt.Errorf("bad bulk line %q", lenLine)
		}
		size, err := strconv.Atoi(lenLine[1:])
		if err != nil {
			return nil, err
		}
		buf := make([]byte, size+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:size]))
	}
	return args, nil
}

func TestMCPSharedRedisSessionAndClientInfo(t *testing.T) {
	rdb := startFakeRedis(t)
	setMCPSharedRedis(rdb)
	t.Cleanup(func() { setMCPSharedRedis(nil) })

	const sid = "redis-shared-session-test"
	const uid = "redis-shared-user-test"
	mcpSessionsMu.Lock()
	delete(mcpSessions, sid)
	mcpSessionsMu.Unlock()
	mcpClientInfoMu.Lock()
	delete(mcpLastClientInfo, uid)
	mcpClientInfoMu.Unlock()

	mcpStoreSession(&mcpSession{ID: sid, UserID: uid, Username: "u"})
	// 模拟另一个副本：本地内存没有该会话，但 Redis 共享键存在 ⇒ 会话有效
	mcpSessionsMu.Lock()
	delete(mcpSessions, sid)
	mcpSessionsMu.Unlock()
	if !mcpSessionExists(sid) {
		t.Fatal("session should be visible through redis across replicas")
	}

	mcpRecordClientInfo(uid, map[string]any{"clientInfo": map[string]any{"name": "sdk-x", "version": "9.9"}})
	mcpClientInfoMu.Lock()
	delete(mcpLastClientInfo, uid)
	mcpClientInfoMu.Unlock()
	ci := mcpLastClient(uid)
	if ci.name != "sdk-x" || ci.version != "9.9" {
		t.Fatalf("clientInfo = %+v, want sdk-x/9.9", ci)
	}

	if err := rdb.Del(context.Background(), mcpRedisSessionPrefix+sid).Err(); err != nil {
		t.Fatalf("del redis key: %v", err)
	}
	if mcpSessionExists(sid) {
		t.Fatal("session should not exist after redis key removed and memory empty")
	}
}

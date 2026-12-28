package dao

// 本文件是目录在线查询的分层守卫（设计 §5.1 / D4）：
//
//	目录搜索的全部 SQL 构建必须收敛在 pkg/dao。服务（pkg/appassembly/directory）、
//	入口与 SDK（sdk/rp/directory）不得出现数据库标识符 / gorm / clause / 手写 SQL 片段。
//
// 守卫用「扫描真实源码」的方式落地：出现违规 token 即测试失败，并给出文件与行号。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 目录搜索分层守卫扫描的目录（相对仓库根）。
var directoryLayerGuardDirs = []string{
	"pkg/appassembly/directory",
	"sdk/rp/directory",
}

// 目录搜索分层守卫禁止出现的 token（非 _test.go 源码）。
var directoryLayerForbiddenTokens = []string{
	"clause.",
	".Where(",
	".Joins(",
	".Order(",
	".Raw(",
	".Exec(",
	".Table(",
	".Find(",
	".Scan(",
	"SELECT ",
	" WHERE ",
	" LIKE ",
}

func TestDirectoryLayerGuard_NoSQLOutsideDAO(t *testing.T) {
	root := findRepoRootForGuard(t)
	var violations []string
	for _, rel := range directoryLayerGuardDirs {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if _, err := os.Stat(abs); err != nil {
			continue
		}
		err := filepath.Walk(abs, func(path string, info os.FileInfo, werr error) error {
			if werr != nil {
				return werr
			}
			if info.IsDir() {
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			data, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			for i, line := range strings.Split(string(data), "\n") {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "//") {
					continue
				}
				for _, tok := range directoryLayerForbiddenTokens {
					if strings.Contains(line, tok) {
						v := path + ":" + itoaGuard(i+1) + " contains " + tok
						violations = append(violations, v)
						break
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", abs, err)
		}
	}
	if len(violations) > 0 {
		t.Fatalf("目录搜索 SQL 构建必须全部收敛在 pkg/dao，以下位置出现禁止 token:\n  %s",
			strings.Join(violations, "\n  "))
	}
}

// contract/directory 是最底层契约：不得依赖 gorm（或任何 ark-iam 内部包）。
func TestDirectoryLayerGuard_ContractStaysPure(t *testing.T) {
	root := findRepoRootForGuard(t)
	data, err := os.ReadFile(filepath.Join(root, "contract", "directory", "directory.go"))
	if err != nil {
		t.Skipf("contract/directory missing: %v", err)
	}
	if strings.Contains(string(data), "gorm.io") {
		t.Fatalf("contract/directory must not depend on gorm")
	}
}

func findRepoRootForGuard(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("cannot find repo root (go.work) from %s", dir)
		}
		dir = parent
	}
}

func itoaGuard(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

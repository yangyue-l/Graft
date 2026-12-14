package tools

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotStoreUndoNewAndExisting(t *testing.T) {
	dir := t.TempDir()
	existingFile := filepath.Join(dir, "exist.txt")
	newFile := filepath.Join(dir, "new.txt")

	if err := os.WriteFile(existingFile, []byte("origin"), 0644); err != nil {
		t.Fatal(err)
	}

	store := NewSnapshotStore()
	store.BeginTurn()

	// 覆盖修改已有文件
	if err := store.RecordBeforeWrite(existingFile, "exist.txt"); err != nil {
		t.Fatalf("RecordBeforeWrite 已有文件失败: %v", err)
	}
	if err := os.WriteFile(existingFile, []byte("modified"), 0644); err != nil {
		t.Fatal(err)
	}

	// 新建文件
	if err := store.RecordBeforeWrite(newFile, "new.txt"); err != nil {
		t.Fatalf("RecordBeforeWrite 新建文件失败: %v", err)
	}
	if err := os.WriteFile(newFile, []byte("created"), 0644); err != nil {
		t.Fatal(err)
	}

	store.CommitTurn()

	items, err := store.Undo()
	if err != nil {
		t.Fatalf("Undo 失败: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("应回滚 2 个文件，got=%d (%v)", len(items), items)
	}

	// 校验已有文件恢复原内容
	data, err := os.ReadFile(existingFile)
	if err != nil || string(data) != "origin" {
		t.Fatalf("exist.txt 未恢复原内容: data=%q, err=%v", string(data), err)
	}
	// 校验新建文件已被删除
	if _, err := os.Stat(newFile); !os.IsNotExist(err) {
		t.Fatalf("new.txt 应被删除，got err=%v", err)
	}
	// 再次 Undo 应报错
	if _, err := store.Undo(); err == nil {
		t.Fatalf("空栈 Undo 应返回错误")
	}
}

func TestSnapshotStoreSameTurnDedup(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "app.go")
	if err := os.WriteFile(target, []byte("v0"), 0644); err != nil {
		t.Fatal(err)
	}

	store := NewSnapshotStore()
	store.BeginTurn()

	// 同一轮连续改两次同一个文件
	if err := store.RecordBeforeWrite(target, "app.go"); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(target, []byte("v1"), 0644)

	if err := store.RecordBeforeWrite(target, "app.go"); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(target, []byte("v2"), 0644)

	store.CommitTurn()

	if _, err := store.Undo(); err != nil {
		t.Fatalf("Undo 失败: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "v0" {
		t.Fatalf("同轮多次修改应回滚到最初版本 v0，got=%q", string(data))
	}
}

func TestSnapshotStoreMultiTurnLIFO(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "counter.txt")
	_ = os.WriteFile(target, []byte("0"), 0644)

	store := NewSnapshotStore()

	// Turn 1: 0 -> 1
	store.BeginTurn()
	_ = store.RecordBeforeWrite(target, "counter.txt")
	_ = os.WriteFile(target, []byte("1"), 0644)
	store.CommitTurn()

	// 空 Turn（没改文件），不应入栈
	store.BeginTurn()
	store.CommitTurn()

	// Turn 2: 1 -> 2
	store.BeginTurn()
	_ = store.RecordBeforeWrite(target, "counter.txt")
	_ = os.WriteFile(target, []byte("2"), 0644)
	store.CommitTurn()

	// 第一次 Undo 回到 1
	if _, err := store.Undo(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(target); string(data) != "1" {
		t.Fatalf("第一次 Undo 应回到 1，got=%q", string(data))
	}

	// 第二次 Undo 回到 0
	if _, err := store.Undo(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(target); string(data) != "0" {
		t.Fatalf("第二次 Undo 应回到 0，got=%q", string(data))
	}
}

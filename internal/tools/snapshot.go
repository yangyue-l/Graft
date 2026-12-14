package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// FileSnapshot 记录单个文件在被修改或新建前的原始状态。
type FileSnapshot struct {
	Path        string
	DisplayPath string
	Existed     bool
	Content     []byte
	Mode        os.FileMode
}

// turnSnapshot 记录一轮（Turn）对话内被修改过的所有文件快照。
type turnSnapshot struct {
	files []FileSnapshot
	seen  map[string]bool // 去重表：同一轮对同一文件多次修改时，仅保留首次修改前的原始快照
}

// SnapshotStore 维护按轮次（Turn）分组的文件快照栈，用于实现不依赖 Git 的 /undo 一键回滚。
type SnapshotStore struct {
	turns   []turnSnapshot
	current *turnSnapshot
}

// NewSnapshotStore 创建一个新的文件快照栈。
func NewSnapshotStore() *SnapshotStore {
	return &SnapshotStore{}
}

// BeginTurn 开启新一轮文件修改快照记录，通常在 Agent.RunTurn 开始时调用。
func (s *SnapshotStore) BeginTurn() {
	s.current = &turnSnapshot{
		seen: make(map[string]bool),
	}
}

// RecordBeforeWrite 在写盘（write_file / edit_file）之前调用，备份目标文件的原始状态。
func (s *SnapshotStore) RecordBeforeWrite(absPath, displayPath string) error {
	if s.current == nil || s.current.seen[absPath] {
		return nil
	}

	snap := FileSnapshot{
		Path:        absPath,
		DisplayPath: displayPath,
	}

	info, err := os.Stat(absPath)
	if errors.Is(err, os.ErrNotExist) {
		snap.Existed = false
	} else if err != nil {
		return err
	} else {
		data, err := os.ReadFile(absPath)
		if err != nil {
			return err
		}
		snap.Existed = true
		snap.Content = data
		snap.Mode = info.Mode()
	}

	s.current.seen[absPath] = true
	s.current.files = append(s.current.files, snap)
	return nil
}

// CommitTurn 结束当前轮次；只有本轮确实修改过至少一个文件时，才压入历史栈 turns。
func (s *SnapshotStore) CommitTurn() {
	if s.current != nil && len(s.current.files) > 0 {
		s.turns = append(s.turns, *s.current)
	}
	s.current = nil
}

// Undo 弹出最近一轮的快照并按逆序还原所有文件，返回本次还原的简要描述列表。
func (s *SnapshotStore) Undo() ([]string, error) {
	if len(s.turns) == 0 {
		return nil, errors.New("没有可回滚的文件修改记录")
	}
	last := len(s.turns) - 1
	turn := s.turns[last]
	s.turns = s.turns[:last]

	results := make([]string, 0, len(turn.files))
	for i := len(turn.files) - 1; i >= 0; i-- {
		snap := turn.files[i]
		if snap.Existed {
			if err := os.MkdirAll(filepath.Dir(snap.Path), 0755); err != nil {
				return results, fmt.Errorf("恢复 %s 创建目录失败: %w", snap.DisplayPath, err)
			}
			if err := os.WriteFile(snap.Path, snap.Content, snap.Mode); err != nil {
				return results, fmt.Errorf("恢复 %s 失败: %w", snap.DisplayPath, err)
			}
			results = append(results, fmt.Sprintf("已恢复 %s", snap.DisplayPath))
		} else {
			if err := os.Remove(snap.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return results, fmt.Errorf("删除新建文件 %s 失败: %w", snap.DisplayPath, err)
			}
			results = append(results, fmt.Sprintf("已删除新建文件 %s", snap.DisplayPath))
		}
	}
	return results, nil
}

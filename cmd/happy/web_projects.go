package main

// 项目树、跨项目会话切换、30 天回收站（对话与项目）、工作区浏览与附件上传接口。

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"happy-agent/internal/session"
	"happy-agent/internal/tui"
)

type webProjectSession struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Updated string `json:"updated"`
	Turns   int    `json:"turns"`
	Current bool   `json:"current"`
}

type webProjectItem struct {
	Name     string              `json:"name"`
	Path     string              `json:"path"`
	Branch   string              `json:"branch,omitempty"`
	Current  bool                `json:"current"`
	Sessions []webProjectSession `json:"sessions"`
}

func (h *webHost) handleProjects(w http.ResponseWriter, r *http.Request) {
	home := h.homeDir()
	curWS := h.live.WorkspaceInfo()
	curSess := h.currentSessionFile()

	recents, _ := session.RecentWorkspaces(home, 60)

	type pEntry struct {
		name string
		path string
	}
	var list []pEntry
	seenCur := false
	for _, rw := range recents {
		if curWS.Root != "" && pathsEqual(rw.Path, curWS.Root) {
			seenCur = true
		}
		list = append(list, pEntry{name: rw.Name, path: rw.Path})
	}
	if curWS.Root != "" && !seenCur {
		name := curWS.Name
		if name == "" {
			name = filepath.Base(curWS.Root)
		}
		list = append([]pEntry{{name: name, path: curWS.Root}}, list...)
	}

	projects := make([]webProjectItem, 0, len(list))
	for _, pe := range list {
		isCur := curWS.Root != "" && pathsEqual(pe.path, curWS.Root)
		item := webProjectItem{
			Name:     firstNonEmpty(pe.name, pe.path),
			Path:     pe.path,
			Current:  isCur,
			Sessions: []webProjectSession{},
		}
		if isCur {
			item.Branch = gitBranch(pe.path)
			raw := h.live.Sessions()
			for _, s := range raw {
				title := strings.TrimSpace(s.Title)
				isCurSess := s.ID != "" && s.ID == curSess
				// 跳过历史遗留的 0 轮无标题空会话（新会话现在均为有实际交流才落盘）
				if !isCurSess && s.Turns == 0 && title == "" {
					continue
				}
				item.Sessions = append(item.Sessions, webProjectSession{
					ID:      s.ID,
					Title:   firstNonEmpty(title, "新对话"),
					Updated: s.Updated,
					Turns:   s.Turns,
					Current: isCurSess,
				})
			}
		} else {
			st := session.NewStore(home, pe.path)
			entries, _ := st.List()
			for _, e := range entries {
				title := strings.TrimSpace(e.Title)
				if e.Turns == 0 && title == "" {
					continue
				}
				item.Sessions = append(item.Sessions, webProjectSession{
					ID:      e.ID,
					Title:   firstNonEmpty(title, "新对话"),
					Updated: shortTime(e.UpdatedAt),
					Turns:   e.Turns,
				})
				if len(item.Sessions) >= 30 {
					break
				}
			}
		}
		projects = append(projects, item)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"currentWorkspace": curWS.Root,
		"currentSession":   curSess,
		"projects":         projects,
	})
}

func (h *webHost) handleProjectNew(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Workspace string `json:"workspace"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	ws := strings.TrimSpace(req.Workspace)
	curWS := h.live.WorkspaceInfo().Root
	if ws != "" && !pathsEqual(ws, curWS) {
		if err := h.live.SwitchWorkspace(ws); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	} else {
		if err := h.live.NewSession(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
	}
	h.afterSessionChange()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleSessionSwitch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Workspace string `json:"workspace"`
		ID        string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	ws := strings.TrimSpace(req.Workspace)
	id := strings.TrimSpace(req.ID)
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "会话 ID 为空"})
		return
	}
	curWS := h.live.WorkspaceInfo().Root
	if (ws == "" || pathsEqual(ws, curWS)) && id == h.currentSessionFile() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	var err error
	if ws != "" {
		err = h.live.SwitchSession(ws, id)
		if err != nil && pathsEqual(ws, curWS) {
			err = h.live.Resume(id)
		}
	} else {
		err = h.live.Resume(id)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.afterSessionChange()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleSessions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"items": nonNil(h.live.Sessions()), "current": h.currentSessionFile(),
	})
}

func (h *webHost) afterSessionChange() {
	h.mu.Lock()
	h.tokPerSec = 0
	h.cacheHitPct = -1
	h.lastCacheRead = 0
	h.lastInputTokens = 0
	h.turnInputTokens = 0
	h.turnCacheRead = 0
	h.mu.Unlock()
	h.syncRoundsFromSession()
	h.publish(webEvent{"reset", map[string]any{}})
	h.pushState()
}

func (h *webHost) handleResume(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := h.live.Resume(req.ID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.afterSessionChange()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleNew(w http.ResponseWriter, r *http.Request) {
	if err := h.live.NewSession(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	h.afterSessionChange()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *webHost) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Workspace string `json:"workspace"`
		ID        string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	curWS := h.live.WorkspaceInfo().Root
	sameWS := req.Workspace == "" || pathsEqual(req.Workspace, curWS)
	if req.ID == "" || (sameWS && req.ID == h.currentSessionFile()) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "不能删除当前正在使用的会话"})
		return
	}
	var (
		deleted []string
		err     error
	)
	if sameWS {
		deleted, err = h.live.DeleteSessions([]string{req.ID})
	} else {
		st := session.NewStore(h.homeDir(), req.Workspace)
		deleted, err = st.DeleteSessions([]string{req.ID})
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":       nonNil(deleted),
		"trashed":       true,
		"retentionDays": session.DefaultTrashRetentionDays,
	})
}

// ───────────────────────── 30 天回收站（对话与项目） ─────────────────────────

type webTrashItem struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Turns         int    `json:"turns"`
	Model         string `json:"model"`
	Workspace     string `json:"workspace"`
	ProjectName   string `json:"projectName"`
	DeletedAt     string `json:"deletedAt"`
	Deleted       string `json:"deleted"`
	ExpiresAt     string `json:"expiresAt"`
	RemainingDays int    `json:"remainingDays"`
}

type webTrashProjectItem struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Workspace     string `json:"workspace"`
	SessionCount  int    `json:"sessionCount"`
	DeletedAt     string `json:"deletedAt"`
	Deleted       string `json:"deleted"`
	ExpiresAt     string `json:"expiresAt"`
	RemainingDays int    `json:"remainingDays"`
}

func (h *webHost) handleProjectDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Workspace string `json:"workspace"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	ws := strings.TrimSpace(req.Workspace)
	if ws == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "缺少项目路径"})
		return
	}
	home := h.homeDir()
	curWS := h.live.WorkspaceInfo().Root
	switched := false
	if curWS != "" && pathsEqual(ws, curWS) {
		// 若删除的是当前活跃项目，先自动切到另一个已记录项目以释放会话文件句柄。
		recents, _ := session.RecentWorkspaces(home, 40)
		fallback := ""
		for _, rw := range recents {
			if !pathsEqual(rw.Path, ws) {
				fallback = rw.Path
				break
			}
		}
		if fallback == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "不能删除唯一正在使用的项目"})
			return
		}
		if err := h.live.SwitchWorkspace(fallback); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		h.afterSessionChange()
		switched = true
	}

	entry, err := session.DeleteProject(home, ws)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":       entry,
		"trashed":       true,
		"retentionDays": session.DefaultTrashRetentionDays,
		"switched":      switched,
	})
}

func (h *webHost) handleTrashList(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	home := h.homeDir()
	_, _, _ = session.PurgeAllExpiredTrash(home, now)
	entries, err := session.ListAllTrash(home)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	items := make([]webTrashItem, 0, len(entries))
	for _, e := range entries {
		pname := filepath.Base(e.Workspace)
		if pname == "" || pname == "." || pname == string(filepath.Separator) {
			pname = e.Workspace
		}
		items = append(items, webTrashItem{
			ID:            e.ID,
			Title:         e.Title,
			Turns:         e.Turns,
			Model:         e.Model,
			Workspace:     e.Workspace,
			ProjectName:   pname,
			DeletedAt:     e.DeletedAt,
			Deleted:       shortTime(e.DeletedAt),
			ExpiresAt:     e.ExpiresAt,
			RemainingDays: e.RemainingDays(now),
		})
	}
	projEntries, _ := session.ListTrashedProjects(home)
	projects := make([]webTrashProjectItem, 0, len(projEntries))
	for _, pe := range projEntries {
		projects = append(projects, webTrashProjectItem{
			ID:            pe.ID,
			Name:          pe.Name,
			Workspace:     pe.Workspace,
			SessionCount:  pe.SessionCount,
			DeletedAt:     pe.DeletedAt,
			Deleted:       shortTime(pe.DeletedAt),
			ExpiresAt:     pe.ExpiresAt,
			RemainingDays: pe.RemainingDays(now),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":         items,
		"projects":      projects,
		"retentionDays": session.DefaultTrashRetentionDays,
	})
}

func (h *webHost) handleTrashRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind      string `json:"kind"`
		Workspace string `json:"workspace"`
		ID        string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.ID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "缺少回收站条目 ID"})
		return
	}
	if req.Kind == "project" {
		entry, err := session.RestoreTrashedProject(h.homeDir(), req.ID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"restored":  []string{entry.ID},
			"workspace": entry.Workspace,
		})
		return
	}
	curWS := h.live.WorkspaceInfo().Root
	sameWS := req.Workspace == "" || pathsEqual(req.Workspace, curWS)
	var (
		restored []string
		err      error
	)
	if sameWS {
		restored, err = h.live.RestoreTrash([]string{req.ID})
	} else {
		st := session.NewStore(h.homeDir(), req.Workspace)
		restored, err = st.RestoreTrash([]string{req.ID})
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restored": nonNil(restored)})
}

func (h *webHost) handleTrashPurge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind      string `json:"kind"`
		Workspace string `json:"workspace"`
		ID        string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.ID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "缺少回收站条目 ID"})
		return
	}
	if req.Kind == "project" {
		entry, err := session.PurgeTrashedProject(h.homeDir(), req.ID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"purged": []string{entry.ID}})
		return
	}
	curWS := h.live.WorkspaceInfo().Root
	sameWS := req.Workspace == "" || pathsEqual(req.Workspace, curWS)
	var (
		purged []string
		err    error
	)
	if sameWS {
		purged, err = h.live.PurgeTrash([]string{req.ID})
	} else {
		st := session.NewStore(h.homeDir(), req.Workspace)
		purged, err = st.PurgeTrash([]string{req.ID})
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"purged": nonNil(purged)})
}

func (h *webHost) handleTrashEmpty(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Workspace string `json:"workspace"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req)
	var (
		n   int
		err error
	)
	if strings.TrimSpace(req.Workspace) == "" {
		n, err = session.EmptyAllTrash(h.homeDir())
	} else if pathsEqual(req.Workspace, h.live.WorkspaceInfo().Root) {
		n, err = h.live.EmptyTrash()
	} else {
		st := session.NewStore(h.homeDir(), req.Workspace)
		n, err = st.EmptyTrash()
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"purged": n})
}

// ───────────────────────── 工作区与附件上传 ─────────────────────────

func (h *webHost) handleWorkspaces(w http.ResponseWriter, r *http.Request) {
	recent, _ := h.live.RecentWorkspaces(20)
	children, _ := h.live.WorkspaceChildren()
	writeJSON(w, http.StatusOK, map[string]any{
		"current": h.live.WorkspaceInfo(), "recent": nonNil(recent), "children": nonNil(children),
	})
}

func (h *webHost) handleWorkspace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "路径为空"})
		return
	}
	if err := h.live.SwitchWorkspace(strings.TrimSpace(req.Path)); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.afterSessionChange()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "workspace": h.live.WorkspaceInfo()})
}

func (h *webHost) handleUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, webUploadMax)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "上传失败（单次上限 64 MiB）: " + err.Error()})
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "没有文件"})
		return
	}
	dir, err := os.MkdirTemp("", "happy-web-upload-*")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()

	var paths []string
	var results []tui.UploadResult
	for i, fh := range files {
		name := filepath.Base(strings.ReplaceAll(fh.Filename, "\\", "/"))
		if name == "." || name == "/" || name == "" {
			name = "upload-" + strconv.Itoa(i)
		}
		if fh.Size > webUploadFileMax {
			results = append(results, tui.UploadResult{Name: name, Size: fh.Size, Err: "超过单文件 20 MiB 上限"})
			continue
		}
		sub := filepath.Join(dir, strconv.Itoa(i))
		if err := os.MkdirAll(sub, 0o700); err != nil {
			results = append(results, tui.UploadResult{Name: name, Err: err.Error()})
			continue
		}
		dst := filepath.Join(sub, name)
		if err := saveUploaded(fh.Open, dst); err != nil {
			results = append(results, tui.UploadResult{Name: name, Err: err.Error()})
			continue
		}
		paths = append(paths, dst)
	}
	if len(paths) > 0 {
		h.ensureRoundsSynced()
		before := len(h.snapshotCoreHistory())
		results = append(results, h.live.UploadAttachments(paths)...)
		if after := h.snapshotCoreHistory(); len(after) > before {
			h.mu.Lock()
			h.pendingAttachMsgs = append(h.pendingAttachMsgs, after[before:]...)
			h.mu.Unlock()
		}
	}
	out := make([]map[string]any, 0, len(results))
	for _, res := range results {
		out = append(out, map[string]any{
			"name": res.Name, "kind": res.Kind, "size": res.Size,
			"injected": res.Injected, "error": res.Err,
		})
	}
	h.pushState()
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func saveUploaded[F io.ReadCloser](open func() (F, error), dst string) error {
	src, err := open()
	if err != nil {
		return err
	}
	defer src.Close()
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, io.LimitReader(src, webUploadFileMax+1)); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

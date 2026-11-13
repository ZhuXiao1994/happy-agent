package i18n

// init 登记界面文案。按模块分组，key 用 "area.thing" 命名。
func init() {
	register(map[string]map[Lang]string{
		// ---- 状态栏 ----
		"status.thinking":      {ZH: "思考深度", EN: "thinking"},
		"status.context":       {ZH: "上下文", EN: "context"},
		"status.cache":         {ZH: "缓存", EN: "cache"},
		"status.perm.workspace": {ZH: "权限：当前目录", EN: "perm:workspace"},
		"status.perm.global":   {ZH: "权限：所有目录", EN: "perm:global"},
		"status.pojia.on":      {ZH: "破甲:开", EN: "pojia:on"},
		"status.pojia.off":     {ZH: "破甲:关", EN: "pojia:off"},
		"status.busy":          {ZH: "⏳ 请求中…", EN: "⏳ working…"},

		// ---- 命令说明（/help 与联想列表共用）----
		"cmd.mode":     {ZH: "切换运行模式（plan/default/yolo/goal）", EN: "switch run mode (plan/default/yolo/goal)"},
		"cmd.model":    {ZH: "查看 / 切换 provider 与模型", EN: "view / switch provider and model"},
		"cmd.provider": {ZH: "查看 / 新增 / 删除供应商配置", EN: "view / add / remove providers"},
		"cmd.perm":     {ZH: "切换文件边界（global/workspace）", EN: "switch file boundary (global/workspace)"},
		"cmd.lang":     {ZH: "切换界面语言（zh/en）", EN: "switch UI language (zh/en)"},
		"cmd.think":    {ZH: "设置思考深度（off/low/medium/high/max）", EN: "set thinking depth (off/low/medium/high/max)"},
		"cmd.pojia":    {ZH: "切换破甲 / 查看注入计数", EN: "toggle pojia / view injection count"},
		"cmd.diff":     {ZH: "列出本会话未回滚的文件改动", EN: "list un-rolled-back file changes this session"},
		"cmd.clean":    {ZH: "清理过期快照备份（需确认）", EN: "clean expired snapshot backups (confirm)"},
		"cmd.undo":     {ZH: "回滚最近 n 轮文件改动（默认 1）", EN: "undo last n turns of file changes (default 1)"},
		"cmd.sessions": {ZH: "列出 / 删除历史会话（选中可恢复或删除）", EN: "list / delete sessions (select to resume or delete)"},
		"cmd.new":      {ZH: "开一个新对话（清空当前上下文）", EN: "start a new conversation (clear context)"},
		"cmd.resume":   {ZH: "恢复指定会话", EN: "resume a session by id"},
		"cmd.help":     {ZH: "查看帮助", EN: "show help"},
		"cmd.quit":     {ZH: "退出", EN: "quit"},

		// ---- /help 表头与用法说明 ----
		"help.header": {ZH: "可用命令:", EN: "Available commands:"},
		"help.usage":  {ZH: "输入 / 开头可联想补全，/help 查看本帮助。", EN: "Type / for completion; /help shows this help."},
	})
}

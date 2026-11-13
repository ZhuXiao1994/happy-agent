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

		// ---- 命令运行期提示（未知命令、用法错误、切换确认等）----
		"msg.unknown_cmd":     {ZH: "未知命令 %s，/help 查看可用命令", EN: "unknown command %s, see /help for available commands"},
		"msg.usage_perm":      {ZH: "用法: /perm [global|workspace]", EN: "usage: /perm [global|workspace]"},
		"msg.usage_lang":      {ZH: "用法: /lang [zh|en]", EN: "usage: /lang [zh|en]"},
		"msg.boundary_now":    {ZH: "边界: %s", EN: "boundary: %s"},
		"msg.boundary_set":    {ZH: "边界已设为 %s", EN: "boundary set to %s"},
		"msg.lang_switched":   {ZH: "语言已切换: %s", EN: "language switched: %s"},
		"msg.lang_current":    {ZH: "当前语言: %s", EN: "current language: %s"},
		"msg.pojia_now":       {ZH: "当前破甲: %s", EN: "pojia now: %s"},
		"msg.pojia_set":       {ZH: "破甲: %s", EN: "pojia: %s"},
		"msg.plan_readonly":   {ZH: "  (plan 覆盖：当前只读)", EN: "  (plan override: read-only)"},
		"msg.unknown_mode":    {ZH: "未知模式 %s，未切换。可用: plan | default | yolo | goal（可只写首字母）", EN: "unknown mode %s, not switched. available: plan | default | yolo | goal (first letter ok)"},
		"msg.mode_now":        {ZH: "当前模式: %s", EN: "current mode: %s"},
		"msg.mode_set":        {ZH: "模式已切换为 %s", EN: "mode switched to %s"},
		"msg.on":              {ZH: "开", EN: "on"},
		"msg.off":             {ZH: "关", EN: "off"},
	})
}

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

		// ---- /model 菜单 ----
		"model.fetching":       {ZH: "正在拉取模型列表（%s）…（不支持 /models 或较慢时退回手输）", EN: "fetching model list (%s)… (falls back to manual input if /models unsupported/slow)"},
		"model.fetch_failed":   {ZH: "拉取模型列表失败：%s", EN: "failed to fetch model list: %s"},
		"model.empty_list":     {ZH: "网关返回空模型列表。", EN: "gateway returned an empty model list."},
		"model.manual_input":   {ZH: "改为手动输入模型名（回车保持当前值 %s）。", EN: "switching to manual model input (Enter keeps current %s)."},
		"model.cur_mark":       {ZH: "* %-32s（当前）", EN: "* %-32s (current)"},
		"model.title":          {ZH: "选择模型（供应商 %s，↑↓ 选择，Enter 确认）:", EN: "select model (provider %s, ↑↓ to move, Enter to confirm):"},
		"model.list_header":    {ZH: "供应商 %s 的模型（当前 %s）:", EN: "models of provider %s (current %s):"},
		"model.pick_num":       {ZH: "输入编号切换（1~%d，回车跳过）: ", EN: "enter number to switch (1~%d, Enter to skip): "},
		"model.invalid":        {ZH: "无效选择 %q（应为 1~%d 的编号）", EN: "invalid choice %q (expected 1~%d)"},
		"model.switched":       {ZH: "已切换模型为 %s（供应商 %s）", EN: "model switched to %s (provider %s)"},
		"model.switch_failed":  {ZH: "切换模型失败: %s", EN: "failed to switch model: %s"},

		// ---- /provider 菜单 ----
		"prov.usage":          {ZH: "用法: /provider [add <名字>|rm <名字>]", EN: "usage: /provider [add <name>|rm <name>]"},
		"prov.select_action":  {ZH: "输入编号选择操作（回车跳过）: ", EN: "enter number to pick action (Enter to skip): "},
		"prov.num_hint":       {ZH: "输入编号切换 provider（回车跳过）: ", EN: "enter number to switch provider (Enter to skip): "},
		"prov.add_item":       {ZH: "+ 新增供应商（填写 base_url / model / key）", EN: "+ add provider (enter base_url / model / key)"},
		"prov.none":           {ZH: "尚未配置任何 provider。", EN: "no provider configured yet."},
		"prov.list_header":    {ZH: "已配置的 provider:", EN: "configured providers:"},
		"prov.select_title":   {ZH: "选择要切换的 provider，或新增（当前标 *）:", EN: "select a provider to switch, or add one (current marked *):"},
		"prov.pick_num":       {ZH: "输入编号切换/新增（1~%d，回车跳过）: ", EN: "enter number to switch/add (1~%d, Enter to skip): "},
		"prov.usage_add":      {ZH: "用法: /provider add <名字>", EN: "usage: /provider add <name>"},
		"prov.usage_rm":       {ZH: "用法: /provider rm <名字>", EN: "usage: /provider rm <name>"},
		"prov.remove_failed":  {ZH: "删除失败: %s", EN: "remove failed: %s"},
		"prov.removed":        {ZH: "已删除 provider %q 的配置。", EN: "removed provider config %q."},
	})
}

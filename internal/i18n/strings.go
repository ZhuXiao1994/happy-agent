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

		// ---- /clean ----
		"clean.no_files":   {ZH: "没有快照文件", EN: "no snapshot files"},
		"clean.usage_head": {ZH: "快照目录：%d 个文件，共 %s", EN: "snapshot dir: %d files, %s total"},
		"clean.will_clean": {ZH: "将清理：超过 14 天且未被 undo 索引引用的备份", EN: "will clean: backups older than 14 days not referenced by undo index"},
		"clean.confirm":    {ZH: "确认清理？输入 yes 继续：", EN: "confirm cleanup? type yes to continue: "},
		"clean.cancelled":  {ZH: "已取消", EN: "cancelled"},
		"clean.nothing":    {ZH: "没有可清理的内容（都还在保留期内或被 undo 引用）", EN: "nothing to clean (all within retention or referenced by undo)"},
		"clean.done":       {ZH: "已清理 %d 个文件，释放 %s", EN: "cleaned %d files, freed %s"},

		// ---- /diff ----
		"diff.none":       {ZH: "本会话还没有文件改动", EN: "no file changes this session"},
		"diff.summary":    {ZH: "本会话改动：%d 个文件，%d 轮可回滚", EN: "changes this session: %d files, %d turns undoable"},
		"diff.turn":       {ZH: "  [第 %d 轮]", EN: "  [turn %d]"},
		"diff.new":        {ZH: "(新建)", EN: "(new)"},
		"diff.modified":   {ZH: "(修改)", EN: "(modified)"},
		"diff.undo_hint":  {ZH: "用 /undo [n] 回滚最近 n 轮", EN: "use /undo [n] to roll back the last n turns"},

		// ---- /undo ----
		"undo.none":         {ZH: "没有可回滚的改动（本会话还没改过文件，或已经全部回滚）", EN: "nothing to undo (no changes yet, or all already reverted)"},
		"undo.partial":      {ZH: "已回滚 %d 个文件，其余失败: %s", EN: "reverted %d files, rest failed: %s"},
		"undo.failed":       {ZH: "回滚失败: %s", EN: "undo failed: %s"},
		"undo.done":         {ZH: "已回滚 %d 个文件（最近 %d 轮）", EN: "reverted %d files (last %d turns)"},

		// ---- /resume ----
		"resume.usage":   {ZH: "用法: /resume <id前缀>", EN: "usage: /resume <id-prefix>"},
		"resume.done":    {ZH: "已恢复会话 %s", EN: "resumed session %s"},

		// ---- /sessions ----
		"sess.none":          {ZH: "本工作区没有历史会话", EN: "no session history in this workspace"},
		"sess.untitled":      {ZH: "(无标题)", EN: "(untitled)"},
		"sess.list_header":   {ZH: "历史会话（最近优先），选中后可恢复/删除:", EN: "session history (newest first); select to resume/delete:"},
		"sess.select_title":  {ZH: "选择会话（↑↓ 选择，Enter 确认）:", EN: "select session (↑↓ to move, Enter to confirm):"},
		"sess.pick_num":      {ZH: "输入编号操作（1~%d，回车跳过）: ", EN: "enter number to act (1~%d, Enter to skip): "},
		"sess.invalid":       {ZH: "无效选择 %q（应为 1~%d 的编号）", EN: "invalid choice %q (expected 1~%d)"},
		"sess.action_title":  {ZH: "会话 %s：", EN: "session %s:"},
		"sess.action_resume": {ZH: "恢复该会话（接着聊）", EN: "resume this session (continue chatting)"},
		"sess.action_delete": {ZH: "删除该会话", EN: "delete this session"},
		"sess.action_cancel": {ZH: "取消", EN: "cancel"},
		"sess.action_pick":   {ZH: "输入编号（1~3，回车跳过）: ", EN: "enter number (1~3, Enter to skip): "},
		"sess.resume_failed": {ZH: "恢复失败: %s", EN: "resume failed: %s"},
		"sess.resumed":       {ZH: "已恢复会话 %s", EN: "resumed session %s"},
		"sess.delete_confirm": {ZH: "确认删除会话 %s「%s」？删除后不可恢复。输入 yes 确认：", EN: "delete session %s \"%s\"? this cannot be undone. type yes to confirm: "},
		"sess.cancelled":     {ZH: "已取消", EN: "cancelled"},
		"sess.delete_failed": {ZH: "删除失败: %s", EN: "delete failed: %s"},
		"sess.delete_none":   {ZH: "没有匹配的会话可删", EN: "no matching sessions to delete"},
		"sess.deleted":       {ZH: "已删除会话 %s", EN: "deleted session %s"},
		"sess.rm_usage":      {ZH: "用法: /sessions rm <id前缀> [<id前缀>...]（可先用 /sessions 看 id）", EN: "usage: /sessions rm <id-prefix> [<id-prefix>...] (use /sessions to see ids)"},
		"sess.rm_none":       {ZH: "没有匹配的会话（前缀: %s）", EN: "no matching sessions (prefix: %s)"},
		"sess.rm_done":       {ZH: "已删除 %d 个会话: %s", EN: "deleted %d sessions: %s"},
		"sess.rm_partial":    {ZH: "（部分文件删除失败: %s）", EN: "(some deletions failed: %s)"},
	})
}

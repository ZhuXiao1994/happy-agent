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
	})
}

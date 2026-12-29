package assist

const (
	GetNetworkStatus    = "get_network_status"
	InspectConnection   = "inspect_connection"
	ExplainRoute        = "explain_route"
	ExplainField        = "explain_field"
	DiagnoseConnection  = "diagnose_connection"
	PreviewConfigChange = "preview_config_change"
	VerifyChange        = "verify_change"
)

type tool struct {
	name, title, description, guard string
}

// Only one explicitly selected item per tool. An optional guard can narrow
// a call to the expected alias, never look up additional data.
var catalog = []tool{
	{GetNetworkStatus, "本机状态", "读取获准快照中的角色、接管范围、内核和配置版本。", ""},
	{InspectConnection, "连接证据", "读取用户所选连接的脱敏时间线、设备、分流和证据缺口。", "connection_id"},
	{ExplainRoute, "分流解释", "区分当时命中与当前配置推演，给出来源、顺序和未满足条件。", "connection_id"},
	{ExplainField, "字段解释", "读取所选字段的版本、有效值、协议与影响，未知默认值不作推断。", "field"},
	{DiagnoseConnection, "故障分析", "读取已有证据支持的事实、假设、未知和复测建议，不发起复测。", "connection_id"},
	{PreviewConfigChange, "修改候选", "仅返回用户已预览的版本绑定候选、局部差异和预计影响，不写入或应用。", "base_version"},
	{VerifyChange, "验证结果", "仅查看已授权的验证记录。分流命中和可达性独立，null 表示未知。", "config_version"},
}

func findTool(name string) (tool, bool) {
	for _, t := range catalog {
		if name == t.name {
			return t, true
		}
	}
	return tool{}, false
}

func toolsList() []object {
	out := make([]object, 0, len(catalog))
	for _, t := range catalog {
		props := object{}
		if t.guard != "" {
			props[t.guard] = object{"type": "string", "minLength": 1, "maxLength": 64,
				"description": "可选。仅核对此次预览中的代号或字段，留空请省略此参数。"}
		}
		out = append(out, object{
			"name": t.name, "title": t.title, "description": t.description,
			"inputSchema": object{"type": "object", "properties": props, "additionalProperties": false},
			"annotations": object{"readOnlyHint": true, "destructiveHint": false,
				"idempotentHint": true, "openWorldHint": false},
		})
	}
	return out
}

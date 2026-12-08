package kinds

func GeneralSettingTypes() map[string]string {
	names := map[valueType]string{typeBool: "boolean", typeInt: "integer", typeString: "string", typeJSON: "object"}
	out := map[string]string{}
	for k, t := range generalSettings {
		out[k] = names[t]
	}
	return out
}

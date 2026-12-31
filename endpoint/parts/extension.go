package parts

import (
	"errors"
	"maps"
)

// DesktopExtension reads the manifest of an extension of the Claude desktop app, which is
// one MCP server. It has the name that people see, or the one of the package when that does
// not fit. os is the system as Go calls it: a manifest can start another program on each. ok
// is false for a manifest of no server.
func DesktopExtension(data []byte, os string, fits func(name string) bool) (srv MCPServer, ok bool, err error) {
	doc, err := decodeObject(data)
	if err != nil {
		return MCPServer{}, false, err
	}
	server := asMap(doc["server"])
	if server == nil {
		return MCPServer{}, false, nil
	}
	name := str(doc["display_name"])
	if pkg := str(doc["name"]); pkg != "" && !fits(name) {
		name = pkg
	}
	if os == "windows" {
		os = "win32"
	}
	start := maps.Clone(asMap(server["mcp_config"]))
	maps.Copy(start, asMap(asMap(start["platform_overrides"])[os]))
	return ServerFrom(name, start), true, nil
}

// ExtensionOn reads the file in which the app keeps the settings of one extension. Like the
// app, it takes an extension for turned off when that file does not say that it is on.
func ExtensionOn(data []byte) (bool, error) {
	doc, err := decodeObject(data)
	if err != nil {
		return false, err
	}
	on, ok := doc["isEnabled"].(bool)
	if !ok && doc["isEnabled"] != nil {
		return false, errors.New("isEnabled is neither true nor false")
	}
	return on, nil
}

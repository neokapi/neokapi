package pluginhost

import (
	"fmt"

	"github.com/neokapi/neokapi/core/plugin/manifest"
)

// NoContextExchangeNotice is the line shown when p's pull, push and server-up
// exchange no project context, and empty when they do.
func NoContextExchangeNotice(p *Plugin) string {
	if p == nil || p.Manifest.Capabilities.HasFeature(manifest.FeatureContextExchange) {
		return ""
	}
	return fmt.Sprintf("warning: the %s plugin %s does not exchange the project's context with this command. "+
		"Run `kapi context sync` to share it, or update the plugin with kapi plugin update", p.Name(), p.Version())
}

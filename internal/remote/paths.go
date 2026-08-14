package remote

import "rex/internal/config"

// defaultManagedKnownHosts is the Rex-managed known_hosts path. It is a
// thin indirection over config so tests can leave HostKeyPolicy.ManagedPath
// empty and still get an isolated file under REX_HOME.
func defaultManagedKnownHosts() string {
	return config.RemoteKnownHostsPath()
}

package core

// The four servers of the game that the program redirects.
const (
	HostAuth          = "merged-nms-auth.nomanssky.com"
	HostStatic        = "merged-nms-static.nomanssky.com"
	HostDiscovery     = "merged-nms-discovery.nomanssky.com"
	HostContentReport = "merged-nms-contentreport.nomanssky.com"
)

// GameHosts returns the redirected hosts in the order of the hosts block.
func GameHosts() []string {
	return []string{HostAuth, HostStatic, HostDiscovery, HostContentReport}
}

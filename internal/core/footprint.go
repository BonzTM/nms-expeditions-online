package core

// What the program leaves on a computer. The 1.1.x releases use the same values, so
// each version can clean up after the other one (AC-30). Do not change them.
const (
	// HostsMarkerStart and HostsMarkerEnd are the first and the last line of the hosts block.
	HostsMarkerStart = "# NMS-EXPEDITIONS-ONLINE-START"
	HostsMarkerEnd   = "# NMS-EXPEDITIONS-ONLINE-END"

	// RedirectAddress is the address of each redirected host. The proxy listens only there.
	RedirectAddress = "127.0.0.1"

	// CACommonName is the subject and the issuer of the CA.
	CACommonName = "NMS Expedition Proxy CA"

	// RevocationListAddress is where Windows gets the revocation list. The server
	// certificate names it, and the session serves it.
	RevocationListAddress = "127.0.0.1:18625"
)

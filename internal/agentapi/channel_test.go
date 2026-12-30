package agentapi

import "testing"

func TestContainersURL(t *testing.T) {
	for url, want := range map[string]bool{
		"https://ops.example": true, "http://localhost:8080": true, "http://10.8.0.25:8081": true, "http://192.168.1.5": true, "http://172.31.0.2/ops": true,
		"http://100.100.1.1:80": true, "http://[fd00::1]:8080": true,
		"http://203.0.113.5:8080": false, "http://172.32.0.1": false, "http://100.128.0.1": false, "http://[2001:db8::1]": false,
		"http://ops.lan": false, "http://10.8.0.25.example.com": false, "http://10.8.0.25@example.com": false, "ftp://10.8.0.25": false, "": false,
	} {
		if got := ContainersURL(url); got != want {
			t.Errorf("%q: %v", url, got)
		}
	}
	if SafeURL("http://10.8.0.25:8081") {
		t.Error("passwords of databases still need https")
	}
}

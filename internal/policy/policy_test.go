package policy

import "testing"

func TestClassify(t *testing.T) {
	cases := []struct {
		cmd  string
		want Class
	}{
		// read-only
		{"ls -la /var/log", Read},
		{"df -h && free -m", Read},
		{"ps aux | grep nginx | wc -l", Read},
		{"docker ps -a", Read},
		{"systemctl status nginx", Read},
		{"systemctl --no-pager status nginx", Read},
		{"find /var/log -name '*.log'", Read},
		{"FOO=bar uptime", Read},
		{"grep rm /etc/passwd", Read}, // "rm" as an argument is not the command
		// write (non-destructive)
		{"systemctl restart nginx", Write},
		{"docker start web", Write},
		{"docker compose up -d", Write},
		{"docker", Write},
		{"echo hi > /etc/motd", Write},
		{"apt-get update", Write},
		{"touch /tmp/x", Write},
		{"cat /etc/passwd; touch /tmp/x", Write},
		{"chmod +x /tmp/deploy.sh", Write},
		{"ufw status", Write},
		{"iptables -L -n", Write},
		{"", Write},
		// routine root / service interruption (runs immediately on trusted hosts with privileged token)
		{"docker restart web", Root},
		{"docker stop web", Root},
		{"docker container stop web", Root},
		{"sudo apt update", Root},
		{"sudo systemctl restart nginx", Root},
		{"sudo cat /var/log/syslog", Root},
		{"sudo -u www-data ls /var/www", Root},
		{"sudo ufw status", Root},
		{"sudo iptables -L -n", Root},
		{"sudo docker restart web", Root},
		{"ls && sudo reboot-nothing", Root},
		{"bash -c 'sudo ls'", Root},
		{"! sudo id", Root},
		{"if sudo id; then echo ok; fi", Root},
		{"< /dev/null sudo id", Root},
		{`sh -c "s'u'do id"`, Root},
		{"find / -maxdepth 0 -exec sudo id +", Root},
		// destructive or security-sensitive (always requires approval via MCP/chat)
		{"rm -rf /tmp/x", Destructive},
		{"/bin/rm file", Destructive},
		{`\rm file`, Destructive},
		{`r""m file`, Destructive},
		{"ls; rm x", Destructive},
		{"ls | xargs rm", Destructive},
		{"echo $(rm -rf /)", Destructive},
		{"echo `rm x`", Destructive},
		{"bash -c 'rm -rf /'", Destructive},
		{"sh -c \"dd if=/dev/zero of=/dev/sda\"", Destructive},
		{"mkfs.ext4 /dev/sdb", Destructive},
		{"shutdown -h now", Destructive},
		{"sudo rm -rf /", Destructive},
		{"sudo -u root rm /tmp/x", Destructive},
		{"FOO=1 reboot", Destructive},
		{"! rm -rf /tmp/x", Destructive},
		{"</dev/null rm /tmp/x", Destructive},
		{`sh -c 'r"m" -rf /tmp/x'`, Destructive},
		{"find / -name x -delete", Destructive},
		{`find /tmp '-delete'`, Destructive},
		{"find / -maxdepth 0 -exec rm {} +", Destructive},
		{"docker compose down", Destructive},
		{"docker system prune -f", Destructive},
		{"docker volume rm data", Destructive},
		{"docker kill web", Destructive},
		{`docker "rm" web`, Destructive},
		{"docker run --privileged alpine id", Destructive},
		{"sudo docker rm web", Destructive},
		{"systemctl reboot", Destructive},
		{"sudo systemctl poweroff", Destructive},
		{"systemctl disable nginx", Destructive},
		{"su -", Destructive},
		{"/usr/bin/sudo -i", Destructive},
		{"sudo -s", Destructive},
		{"sudo bash -c 'id'", Destructive},
		{"sudo", Destructive},
		{"runuser -u root -- id", Destructive},
		{"systemd-run /bin/sh", Destructive},
		{"echo $(sudo cat /etc/shadow)", Destructive},
		{"cat /etc/shadow", Destructive},
		{"cat /etc/sudoers", Destructive},
		{"cat /root/.ssh/id_rsa", Destructive},
		{"cat /home/ops/.ssh/authorized_keys", Destructive},
		{"sudo passwd root", Destructive},
		{"sudo userdel alice", Destructive},
		{"sudo ufw disable", Destructive},
		{"sudo iptables -F", Destructive},
		{"chmod 4755 /tmp/x", Destructive},
		{"chmod u+s /tmp/x", Destructive},
		{"sysctl -w net.ipv4.ip_forward=1", Destructive},
		// write hardening regressions
		{"find /tmp -fprint0 /tmp/out", Write},
		{"sort -o /etc/passwd /etc/passwd", Write},
		{"sort -uo /etc/passwd /etc/passwd", Write},
		{"sort --compress-program=sh /etc/hosts", Write},
		{"dmesg -c", Write},
		{"date -s '2026-01-01'", Write},
		{"journalctl --vacuum-size=1M", Write},
		// malformed / forbidden
		{"ls\x00rm", Forbidden},
	}
	for _, c := range cases {
		if got := Classify(c.cmd); got != c.want {
			t.Errorf("Classify(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
}

// Expansions hiding the command name can never be classified as "read".
func TestObfuscationIsNeverRead(t *testing.T) {
	for _, cmd := range []string{"$CMD", "$(echo rm) x", "${X} y", "r* file", "~/bin/x", "a=b; $a"} {
		if got := Classify(cmd); got == Read {
			t.Errorf("Classify(%q) = read", cmd)
		}
	}
}

func TestDecide(t *testing.T) {
	cases := []struct {
		profile string
		class   Class
		want    Decision
	}{
		{ProfileRestricted, Read, Allow},
		{ProfileRestricted, Write, NeedsApproval},
		{ProfileRestricted, Root, NeedsApproval},
		{ProfileRestricted, Destructive, NeedsApproval},
		{ProfileTrusted, Read, Allow},
		{ProfileTrusted, Write, Allow},
		{ProfileTrusted, Root, Allow},               // routine sudo & docker stop/restart run immediately on trusted
		{ProfileTrusted, Destructive, NeedsApproval}, // sensitive/destructive always wait for approval
		{ProfileTrusted, Forbidden, Deny},
		{ProfileRestricted, Forbidden, Deny},
		{"unknown", Write, NeedsApproval}, // unknown profile = restricted
		{"unknown", Root, NeedsApproval},
	}
	for _, c := range cases {
		if got := Decide(c.profile, c.class); got != c.want {
			t.Errorf("Decide(%s, %v) = %v, want %v", c.profile, c.class, got, c.want)
		}
	}
}

func TestIsSensitivePath(t *testing.T) {
	for _, p := range []string{
		"/etc/shadow", "/etc/gshadow", "/etc/sudoers", "/etc/sudoers.d/ops",
		"/etc/ssh/sshd_config", "/etc/ssh/ssh_host_ed25519_key", "/etc/pam.d/sshd",
		"/root/.ssh/id_ed25519", "/home/alice/.ssh/id_rsa", "/home/alice/.ssh/authorized_keys",
	} {
		if !IsSensitivePath(p) {
			t.Errorf("IsSensitivePath(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"/etc/passwd", "/etc/nginx/nginx.conf", "/var/log/syslog", "/tmp/test.txt"} {
		if IsSensitivePath(p) {
			t.Errorf("IsSensitivePath(%q) = true, want false", p)
		}
	}
}

// Package policy classifies a shell command and decides whether it can run immediately.
//
// It is a safety net against common mistakes and abuse, NOT a sandbox: the shell has too much
// syntax to parse completely. When in doubt, classification goes up (more restrictive).
// The real boundary remains the non-privileged SSH user on the host.
package policy

import (
	"path"
	"strings"
)

type Class int

const (
	Read        Class = iota // read-only
	Write                    // non-destructive changes
	Root                     // routine privilege escalation (sudo <cmd>) or service interruption (docker stop/restart)
	Destructive              // destructive or security-sensitive: always requires approval via MCP/chat
	Forbidden                // malformed input (e.g. NUL byte): never executed
)

type Decision int

const (
	Allow Decision = iota
	NeedsApproval
	Deny
)

const (
	ProfileTrusted    = "trusted"
	ProfileRestricted = "restricted"
)

func ValidProfile(p string) bool { return p == ProfileTrusted || p == ProfileRestricted }

// Decide: trusted runs read, write and routine root commands immediately, requiring approval only
// for destructive/sensitive commands; restricted runs only read-only commands immediately.
func Decide(profile string, c Class) Decision {
	switch {
	case c == Forbidden:
		return Deny
	case c == Destructive:
		return NeedsApproval
	case (c == Write || c == Root) && profile != ProfileTrusted:
		return NeedsApproval
	}
	return Allow
}

func (c Class) String() string {
	return [...]string{"read", "write", "root", "destructive", "forbidden"}[c]
}

// Destructive or security-sensitive commands: always require human approval via MCP/chat,
// even on trusted hosts.
var destructive = set(
	// filesystem / disk / data destruction
	"rm", "dd", "shred", "mkswap", "fdisk", "sfdisk", "parted", "gdisk", "cfdisk", "wipefs",
	"blkdiscard", "truncate", "lvremove", "vgremove", "pvremove",
	// power / reboot
	"shutdown", "reboot", "halt", "poweroff", "init", "telinit",
	// interactive privilege switching / namespaces
	"su", "runuser", "systemd-run", "chroot", "nsenter",
	// accounts / authentication / sudoers
	"passwd", "chpasswd", "useradd", "userdel", "usermod", "groupadd", "groupdel", "groupmod",
	"adduser", "deluser", "visudo", "vipw", "vigr", "gpasswd", "chage",
	// kernel / boot / unmount
	"insmod", "rmmod", "modprobe", "umount", "grub-install", "update-grub", "efibootmgr",
)

// Firewall commands: read-only queries (e.g. `ufw status`, `iptables -L`) are allowed as routine,
// while rule modifications are destructive/sensitive.
var firewall = set("iptables", "ip6tables", "iptables-restore", "ip6tables-restore", "nft", "ufw", "firewall-cmd")

var root = set("sudo", "doas", "pkexec", "run0")

var shells = set("sh", "bash", "zsh", "dash", "ksh", "fish", "csh", "tcsh", "ash")

// Shell keywords and negation tokens that can precede a command inside a segment.
var shellKeywords = set("!", "if", "then", "else", "elif", "do", "while", "until", "coproc")

// Commands that execute other commands: cannot inspect cleanly, so scan every token.
var wrappers = set("sh", "bash", "zsh", "dash", "ksh", "fish", "csh", "tcsh", "ash", "xargs", "env", "nohup", "exec", "eval",
	"source", ".", "timeout", "nice", "ionice", "watch", "busybox", "setsid", "script", "python", "python3", "perl",
	"ruby", "node", "php", "awk", "gawk", "ssh", "command", "builtin", "time", "stdbuf", "flock")

var readOnly = set("ls", "cat", "head", "tail", "grep", "egrep", "fgrep", "df", "du", "free", "uptime", "ps", "whoami",
	"id", "hostname", "uname", "date", "pwd", "echo", "true", "false", "stat", "wc", "sort", "uniq", "cut", "lsblk",
	"lscpu", "lsof", "ss", "netstat", "journalctl", "dmesg", "which", "file", "find", "docker", "systemctl", "w", "who",
	"last", "lsmod", "lspci", "lsusb", "nproc", "arch", "basename", "dirname", "realpath", "readlink", "md5sum", "sha256sum")

var dockerRead = set("ps", "images", "logs", "inspect", "stats", "info", "version", "top", "port", "diff")

// Routine service interruptions: privileged level, runs immediately on trusted hosts.
var dockerDisruptive_ = set("stop", "restart", "pause", "unpause")

// Destructive or privileged container actions: always require approval via MCP/chat.
var dockerDestructive_ = set("kill", "rm", "rmi", "prune", "down")

var systemctlRead = set("status", "is-active", "is-enabled", "is-failed", "list-units", "list-unit-files", "show", "cat")

var systemctlDestructive_ = set("poweroff", "reboot", "halt", "kexec", "rescue", "emergency", "disable", "mask")

// sudo flags that consume the next token as an argument.
var sudoArgFlags = set("-u", "-g", "-C", "-D", "-R", "-T", "-h", "-p", "-r", "-t", "-U",
	"--user", "--group", "--close-from", "--chdir", "--chroot", "--command-timeout",
	"--host", "--prompt", "--role", "--type", "--other-user")

var sudoSimpleFlags = set("-A", "-b", "-E", "-H", "-K", "-k", "-l", "-n", "-P", "-S", "-v", "-V",
	"--askpass", "--background", "--preserve-env", "--set-home", "--remove-timestamp",
	"--reset-timestamp", "--list", "--non-interactive", "--preserve-groups", "--stdin",
	"--validate", "--version")

func set(items ...string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, i := range items {
		m[i] = true
	}
	return m
}

// IsSensitivePath reports whether p references a security-sensitive system file (credentials,
// sudoers, SSH private keys, authorized_keys, PAM/sshd configuration).
func IsSensitivePath(p string) bool {
	s := normalizeArg(p)
	if s == "" {
		return false
	}
	// Strip common leading prefixes like file= or redirection operators.
	if idx := strings.IndexByte(s, '='); idx >= 0 && strings.Contains(s[idx+1:], "/") {
		s = s[idx+1:]
	}
	s = strings.TrimLeft(s, "<>")
	if s == "" {
		return false
	}
	cleaned := s
	if strings.HasPrefix(s, "/") {
		cleaned = path.Clean(s)
	}
	switch {
	case cleaned == "/etc/shadow" || cleaned == "/etc/shadow-" ||
		cleaned == "/etc/gshadow" || cleaned == "/etc/gshadow-" ||
		cleaned == "/etc/sudoers" || strings.HasPrefix(cleaned, "/etc/sudoers.") || strings.HasPrefix(cleaned, "/etc/sudoers/") ||
		cleaned == "/etc/ssh/sshd_config" || strings.HasPrefix(cleaned, "/etc/ssh/sshd_config.d/") ||
		strings.HasPrefix(cleaned, "/etc/ssh/ssh_host_") ||
		cleaned == "/etc/pam.d" || strings.HasPrefix(cleaned, "/etc/pam.d/") ||
		cleaned == "/root/.ssh" || strings.HasPrefix(cleaned, "/root/.ssh/"):
		return true
	case strings.Contains(s, "/.ssh/authorized_keys") || strings.Contains(s, "/.ssh/id_") ||
		path.Base(cleaned) == "authorized_keys":
		return true
	}
	return false
}

// Classify returns the highest class across all commands in the script.
func Classify(command string) Class {
	if strings.ContainsRune(command, 0) {
		return Forbidden
	}
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return Write
	}
	result := Read
	needsScan := strings.ContainsAny(cmd, "`") || strings.Contains(cmd, "$(") || strings.Contains(cmd, "<(") || strings.Contains(cmd, ">(")
	if strings.Contains(cmd, ">") { // redirection = file write
		result = max(result, Write)
		needsScan = true
	}

	// Any reference to a sensitive path (e.g. /etc/shadow, /etc/sudoers, SSH private keys)
	// elevates the command to Destructive even for read-only tools like cat/grep.
	for _, tok := range strings.FieldsFunc(cmd, isPathTokenSep) {
		if IsSensitivePath(tok) {
			result = max(result, Destructive)
			break
		}
	}

	for _, seg := range segments(cmd) {
		words := strings.Fields(seg)
		// Strip leading shell keywords, variable assignments, and leading redirections (e.g. `</dev/null rm ...`).
		for len(words) > 0 {
			w := words[0]
			if shellKeywords[w] || isAssignment(w) {
				words = words[1:]
				continue
			}
			if isLeadingRedir(w) {
				words = words[1:]
				// If redirection has no inline target (e.g. `< /dev/null`), skip the filename token too.
				if (w == "<" || w == ">" || w == ">>" || strings.HasSuffix(w, "<") || strings.HasSuffix(w, ">")) && len(words) > 0 {
					words = words[1:]
				}
				continue
			}
			break
		}
		if len(words) == 0 {
			continue
		}

		// Peel privilege wrappers (sudo/doas/pkexec/run0) so routine `sudo <cmd>` stays Root while
		// `sudo rm`, `sudo -i`, `sudo bash`, `sudo docker rm`, `sudo systemctl reboot` become Destructive.
		underRoot := false
		for len(words) > 0 && root[normalize(words[0])] {
			underRoot = true
			result = max(result, Root)
			rest, interactive, unknownFlag := stripPrivilegePrefix(normalize(words[0]), words[1:])
			if interactive || len(rest) == 0 {
				result = max(result, Destructive)
				needsScan = true
				words = nil
				break
			}
			if unknownFlag {
				needsScan = true
			}
			// Skip any VAR=val assignments passed after sudo (e.g. `sudo DEBIAN_FRONTEND=noninteractive apt ...`).
			for len(rest) > 0 && isAssignment(rest[0]) {
				rest = rest[1:]
			}
			if len(rest) == 0 {
				result = max(result, Destructive)
				words = nil
				break
			}
			words = rest
		}
		if len(words) == 0 {
			continue
		}

		name := normalize(words[0])
		if underRoot && shells[name] {
			// Spawning a root shell (`sudo bash`, `sudo sh -c ...`) is always sensitive.
			needsScan = true
			result = max(result, Destructive)
			continue
		}

		switch {
		case destructive[name] || strings.HasPrefix(name, "mkfs"):
			result = max(result, Destructive)
		case firewall[name]:
			if !firewallReadOnly(name, words[1:]) {
				result = max(result, Destructive)
			} else {
				result = max(result, Write)
			}
		case wrappers[name]:
			needsScan = true
			result = max(result, Write)
		case strings.ContainsAny(name, "$*?[]~{}\\") || name == "":
			// command name depends on expansion: cannot know what will run
			needsScan = true
			result = max(result, Write)
		case name == "docker" && dockerDestructive(words[1:]):
			result = max(result, Destructive)
		case name == "docker" && dockerDisruptive(words[1:]):
			result = max(result, Root)
		case name == "docker" && dockerExecs(words[1:]):
			needsScan = true
			result = max(result, Write)
		case name == "systemctl" && systemctlDestructive(words[1:]):
			result = max(result, Destructive)
		case name == "find" && findDeletes(words[1:]):
			result = max(result, Destructive)
		case name == "find" && !readOnlyArgs(name, words[1:]):
			needsScan = true
			result = max(result, Write)
		case name == "chmod" && chmodSensitive(words[1:]):
			result = max(result, Destructive)
		case name == "sysctl" && sysctlWrites(words[1:]):
			result = max(result, Destructive)
		case !readOnly[name] || !readOnlyArgs(name, words[1:]):
			result = max(result, Write)
		}
	}

	if needsScan {
		// Inside wrappers, substitutions, redirections, or unknown sudo flags: any destructive or
		// firewall token upgrades to Destructive, any root token upgrades to Root.
		for _, w := range strings.FieldsFunc(cmd, isSeparator) {
			n := normalize(w)
			switch {
			case destructive[n] || firewall[n] || strings.HasPrefix(n, "mkfs"):
				result = max(result, Destructive)
			case root[n]:
				result = max(result, Root)
			}
		}
	}
	return result
}

// stripPrivilegePrefix strips flags from sudo/doas/pkexec/run0 and returns the inner command.
// interactive is true for login/shell flags (-i, -s, --login, --shell).
func stripPrivilegePrefix(prog string, args []string) (rest []string, interactive bool, unknownFlag bool) {
	i := 0
	for i < len(args) {
		tok := normalizeArg(args[i])
		if tok == "--" {
			return args[i+1:], false, unknownFlag
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			return args[i:], false, unknownFlag
		}
		if prog == "sudo" {
			if tok == "-i" || tok == "-s" || tok == "--login" || tok == "--shell" {
				return nil, true, unknownFlag
			}
			if !strings.HasPrefix(tok, "--") && strings.ContainsAny(tok[1:], "is") {
				return nil, true, unknownFlag
			}
			if sudoArgFlags[tok] {
				i += 2
				continue
			}
			if strings.HasPrefix(tok, "--") && strings.Contains(tok, "=") {
				i++
				continue
			}
			if sudoSimpleFlags[tok] {
				i++
				continue
			}
			// Combined short flags like -nE or -Hu (unknown combo triggers scan).
			unknownFlag = true
			i++
			continue
		}
		if prog == "doas" {
			if tok == "-s" {
				return nil, true, unknownFlag
			}
			if tok == "-u" || tok == "-C" {
				i += 2
				continue
			}
			if tok == "-n" || tok == "-L" {
				i++
				continue
			}
		}
		unknownFlag = true
		i++
	}
	return nil, false, unknownFlag
}

func dockerExecs(args []string) bool {
	for _, a := range args {
		n := normalizeArg(a)
		if n == "run" || n == "exec" {
			return true
		}
	}
	return false
}

func dockerDestructive(args []string) bool {
	for _, a := range args {
		n := normalizeArg(a)
		if dockerDestructive_[n] || n == "--privileged" {
			return true
		}
	}
	return false
}

// dockerDisruptive checks all arguments (also after "compose", "container", "-H host"...):
// a false positive only raises the class, which is the safe side.
func dockerDisruptive(args []string) bool {
	for _, a := range args {
		n := normalizeArg(a)
		if dockerDisruptive_[n] {
			return true
		}
	}
	return false
}

func systemctlDestructive(args []string) bool {
	for _, a := range args {
		n := normalizeArg(a)
		if !strings.HasPrefix(n, "-") {
			return systemctlDestructive_[n]
		}
	}
	return false
}

func findDeletes(args []string) bool {
	for _, a := range args {
		if normalizeArg(a) == "-delete" {
			return true
		}
	}
	return false
}

func firewallReadOnly(name string, args []string) bool {
	switch name {
	case "ufw":
		for _, a := range args {
			n := normalizeArg(a)
			if !strings.HasPrefix(n, "-") {
				return n == "status"
			}
		}
		return false
	case "nft":
		for _, a := range args {
			n := normalizeArg(a)
			if !strings.HasPrefix(n, "-") {
				return n == "list"
			}
		}
		return false
	case "iptables", "ip6tables":
		hasList := false
		for _, a := range args {
			n := normalizeArg(a)
			switch n {
			case "-L", "-S", "--list", "--list-rules":
				hasList = true
			case "-A", "-I", "-D", "-R", "-F", "-X", "-Z", "-N", "-P", "-E",
				"--append", "--insert", "--delete", "--replace", "--flush", "--delete-chain", "--zero", "--new-chain", "--policy", "--rename-chain":
				return false
			}
		}
		return hasList
	case "firewall-cmd":
		if len(args) == 0 {
			return false
		}
		for _, a := range args {
			n := normalizeArg(a)
			if !strings.HasPrefix(n, "--list") && !strings.HasPrefix(n, "--get") && n != "--state" && !strings.HasPrefix(n, "--zone=") {
				return false
			}
		}
		return true
	}
	return false
}

func chmodSensitive(args []string) bool {
	for _, a := range args {
		n := normalizeArg(a)
		if strings.Contains(n, "+s") || strings.Contains(n, "=s") {
			return true
		}
		// 4-digit octal mode with setuid/setgid bit (e.g. 4755, 2755, 6755).
		if len(n) == 4 && (n[0] == '2' || n[0] == '4' || n[0] == '6' || n[0] == '7') &&
			n[1] >= '0' && n[1] <= '7' && n[2] >= '0' && n[2] <= '7' && n[3] >= '0' && n[3] <= '7' {
			return true
		}
	}
	return false
}

func sysctlWrites(args []string) bool {
	for _, a := range args {
		n := normalizeArg(a)
		if n == "-w" || n == "--write" || n == "-p" || n == "--load" || strings.Contains(n, "=") {
			return true
		}
	}
	return false
}

func readOnlyArgs(name string, args []string) bool {
	switch name {
	case "docker":
		return len(args) > 0 && dockerRead[normalizeArg(args[0])]
	case "systemctl":
		for _, a := range args {
			n := normalizeArg(a)
			if !strings.HasPrefix(n, "-") {
				return systemctlRead[n]
			}
		}
		return false
	case "find":
		for _, a := range args {
			switch normalizeArg(a) {
			case "-exec", "-execdir", "-ok", "-okdir", "-delete", "-fprint", "-fprint0", "-fprintf", "-fls":
				return false
			}
		}
	case "sort":
		for _, a := range args {
			n := normalizeArg(a)
			if n == "-o" || strings.HasPrefix(n, "--output") || strings.HasPrefix(n, "--compress-program") {
				return false
			}
			// Combined short flags like -uo file or -ofile.
			if strings.HasPrefix(n, "-") && !strings.HasPrefix(n, "--") && strings.ContainsRune(n[1:], 'o') {
				return false
			}
		}
	case "dmesg":
		for _, a := range args {
			n := normalizeArg(a)
			if n == "-c" || n == "-C" || n == "-D" || n == "-E" || n == "-n" ||
				n == "--clear" || n == "--read-clear" || n == "--console-off" || n == "--console-on" ||
				strings.HasPrefix(n, "--console-level") {
				return false
			}
			if strings.HasPrefix(n, "-") && !strings.HasPrefix(n, "--") && strings.ContainsAny(n[1:], "cCDEn") {
				return false
			}
		}
	case "date":
		for _, a := range args {
			n := normalizeArg(a)
			if n == "-s" || strings.HasPrefix(n, "--set") || (strings.HasPrefix(n, "-") && !strings.HasPrefix(n, "--") && strings.ContainsRune(n[1:], 's')) {
				return false
			}
		}
	case "journalctl":
		for _, a := range args {
			n := normalizeArg(a)
			if strings.HasPrefix(n, "--vacuum-") || n == "--rotate" || n == "--flush" ||
				n == "--relinquish-var" || n == "--smart-relinquish-var" || n == "--sync" {
				return false
			}
		}
	}
	return true
}

func isLeadingRedir(w string) bool {
	i := 0
	for i < len(w) && w[i] >= '0' && w[i] <= '9' {
		i++
	}
	return i < len(w) && (w[i] == '<' || w[i] == '>')
}

// normalizeArg strips quotes and backslashes without path.Base (for flags and subcommands).
func normalizeArg(w string) string {
	return strings.NewReplacer(`"`, "", `'`, "", `\`, "").Replace(w)
}

// segments splits on ; & | newline ( ) { } ` and $( so the first token of each piece is a command.
func segments(s string) []string {
	r := strings.NewReplacer("$(", "\x00", "<(", "\x00", ">(", "\x00", "`", "\x00", ";", "\x00", "&", "\x00",
		"|", "\x00", "\n", "\x00", "(", "\x00", ")", "\x00", "{", "\x00", "}", "\x00")
	return strings.Split(r.Replace(s), "\x00")
}

func isSeparator(r rune) bool {
	// Keep quotes out of separators so normalize() sees obfuscated tokens like r"m" or s'u'do intact.
	return strings.ContainsRune(" \t\r\n;&|(){}`<>$=,", r)
}

func isPathTokenSep(r rune) bool {
	return strings.ContainsRune(" \t\r\n;&|(){}`", r)
}

func isAssignment(w string) bool {
	i := strings.IndexByte(w, '=')
	if i <= 0 {
		return false
	}
	for _, r := range w[:i] {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// normalize strips quotes, backslashes and path: '/bin/rm', \rm and r"m" become "rm".
func normalize(w string) string {
	w = strings.NewReplacer(`"`, "", `'`, "", `\`, "").Replace(w)
	return path.Base(w)
}

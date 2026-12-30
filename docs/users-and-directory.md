# Users, roles and directory sign-in

## Roles

| Role | Can do |
|---|---|
| **Admin** | Everything: approve or deny requests, terminals, Proxmox console, credentials, hosts, users, directories, tokens. |
| **Operator** | Ask for changes at the *write* level (run commands, change files, `docker start`, Proxmox start/shutdown/reboot/backup). Requests go through the same policy and **Approvals** queue; an operator sees only their own and cannot decide them. Nothing *root-level* (sudo, Docker stop/restart, Proxmox stop/snapshot/clone/create/edit/delete). |
| **Read-only** | Look, never change. |

MCP tokens and OAuth sign-ins of non-admins stay read-only, whatever the role. The role is checked again when an approval is decided: if the requester was demoted meanwhile, nothing runs.

## Local users

**Users** page: add, change role, disable/enable, reset password. Users are never deleted, only disabled (the audit log keeps pointing at them). You cannot change yourself, and the last active local admin cannot be demoted or disabled. A reset does not close sessions that are already open.

Forgot the admin password? Where OpsGate runs:

```sh
docker compose exec opsgate opsgate reset-password admin@opsgate.local
```

It prints a new random password once (or uses `OPSGATE_NEW_PASSWORD`) and writes an audit entry. Only local accounts.

## Active Directory / LDAP

**Users → Directory sign-in → Add directory.** Type a domain controller or the domain itself (`dc1.corp.example.com` or `corp.example.com`) and press **Detect**: OpsGate reads the type, domain, search base and certificate from the server, without signing in. Then give an account and its password. Everything found can be changed under **Settings**, or typed from scratch with **Enter the settings by hand**.

If you type the domain, OpsGate connects to the domain controller that answered, not to the domain name (each controller has its own certificate). One directory covers one domain: add the other domains of a forest separately. **Without a certificate**: Windows installs none for LDAPS by itself. If the domain controller has no certificate, Detect falls back to **Kerberos** (`krb5://dc1.corp.example.com`): the service account's ticket proves the server and encrypts the whole conversation, and passwords never cross the network. A connection that cannot be encrypted is refused. Kerberos needs:

- the domain controller's full name to resolve from OpsGate, and ports 88 and 389 (TCP) open;
- clocks within 5 minutes of each other;
- a service account of the same domain, given by name (not a DN), with AES keys (any account whose password was changed on Windows Server 2008 or later).

To use TLS instead, install a certificate from your CA (AD CS) or a self-signed one (OpsGate pins it) and add the directory again.

- **Server**: `ldaps://dc1.corp.example.com` (or `ldap://…`, which is upgraded with StartTLS, or `krb5://…` for Active Directory with Kerberos). A connection that cannot be encrypted is refused.
- **Certificate**: paste its SHA-256 fingerprint, or leave it empty and OpsGate pins the one the server shows now. If it changes later, sign-in stops until you add the directory again.
- **Service account**: a read-only account (DN or `user@domain`; for Active Directory the short name is enough), only used to find people and groups. It does not need to be an administrator. Its password is stored encrypted and never shown again.
- **Search base**: e.g. `DC=corp,DC=example,DC=com`.
- Default user filter: Active Directory matches `sAMAccountName`, `userPrincipalName` or `mail`; other LDAP matches `uid` or `mail`. Typed values are escaped.
- **Nested groups** (AD only): also count groups inside groups.

Then open **Groups and roles**, search a group, choose its role. **Without a mapped group nobody can sign in**, even people who exist in the directory. If someone belongs to several mapped groups, the highest role wins. **Check a person** shows the groups, the role and the limits they would get, without a password.

### Tutorial: a read-only group, step by step

The same steps are in the app: **Groups and roles → How to create a group and what to give it**.

1. **Create the group in Active Directory** (OpsGate never writes to the directory). In *Active Directory Users and Computers*: right-click a folder, **New → Group**, name `OpsGate-ReadOnly`, scope **Global**, type **Security**. Then open it, **Members → Add**. Or in PowerShell on the domain controller:

   ```powershell
   New-ADGroup -Name "OpsGate-ReadOnly" -GroupScope Global -GroupCategory Security
   Add-ADGroupMember -Identity "OpsGate-ReadOnly" -Members mario.rossi
   ```

2. **Put the hosts in folders**, if the group must see only some of them: create the folders in *Folders, groups & tags*, then choose the folder in each host's settings.
3. **Map the group**: *Users → Directory sign-in → Groups and roles*, search `OpsGate`, click the group, choose **Read-only**, open **Can reach**, choose folders and sections, **Save**.
4. **Check it**: open the window again, **Check a person**, type `mario.rossi`. Then have them sign in.

What to give:

| For | Group name | Role | Host folders | Sections |
|---|---|---|---|---|
| Look only | `OpsGate-ReadOnly` | Read-only | All hosts | Hosts, Monitoring, Docker containers, Backups |
| One team or customer | `OpsGate-Milan-ReadOnly` | Read-only | Their folder | Hosts, Monitoring |
| Monitoring screen | `OpsGate-Monitoring` | Read-only | All hosts | Monitoring |
| Technician | `OpsGate-Operators` | Operator | The folders they manage | Hosts, Monitoring, Docker containers, Backups |
| Administrator | `OpsGate-Admins` | Admin | No limits | No limits |

- Read-only people with the **Hosts** section can also open and download files from those hosts (what the host's SSH account can read, except system secrets such as `/etc/shadow` and SSH private keys). Leave Hosts out if they should only see graphs.
- Do not use *Domain Users*: it is everyone's primary group, which Active Directory does not list among a person's groups, so it does not count here.

### Limit a group to some folders and sections

Under each operator or read-only group, open **Can reach** and choose:

- **Host folders**: only the hosts in these folders and the ones below them. Hosts in no folder are not shown. The limit also covers everything tied to a host: files, commands, containers, monitoring, alerts, backups, credentials, dashboard numbers.
- **Sections**: Hosts, Monitoring, Docker containers, Kubernetes, Proxmox, Backups, Audit log, AI Assistant, Credentials. Overview and one's own approval requests are always there.

The server enforces both on every request, in the AI assistant and on MCP tokens too; the menu only follows. Refused sections are written to the audit log (`access.denied`).

- **Kubernetes and Proxmox** belong to no folder. A group limited to folders does not get them, unless you tick them under Sections: it then reaches *all* the clusters or servers.
- **Several groups**: the highest role wins, with the limits of the groups that give *that* role, added together. An operator on one folder who is also a reader everywhere is an operator on that folder and sees nothing else.
- **Changes apply at once**, also to people already signed in. Who is left in no mapped group is signed out. Group changes made *in the directory* are read at the next sign-in. A file transfer or command already running is not cut.
- **Audit log**: a folder-limited person sees only their own entries, because entries name hosts of other folders.
- Alert channels, and monitoring targets or checks tied to no host, are hidden from folder-limited people.
- Deleting a folder never widens access: a group whose only folder is deleted sees no hosts.
- Administrators and local accounts have no limits.

On the sign-in page people choose the domain or **Local OpsGate account**; the browser remembers the last choice. The names of the enabled directories are therefore visible to anyone who can open that page.

People sign in with the short name, `user@domain` or email, and the directory password (never stored here). The account is created at the first sign-in and its role follows the groups at every sign-in. A local account with the same email is never taken over: the two stay separate accounts, and the choice on the sign-in page says which one is meant. Disabling a person in OpsGate keeps them out even if the directory accepts them. A directory with people who have signed in cannot be deleted, only disabled.

Not done: creating users or groups inside Active Directory, syncing people before they sign in, and a test against a real AD (the filters and `memberOf` are the standard ones, checked only against a fake LDAP server).

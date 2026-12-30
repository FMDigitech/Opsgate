set -e
samba-tool domain provision --realm=CORP.TEST --domain=CORP --server-role=dc --dns-backend=SAMBA_INTERNAL --adminpass=Admin-Passw0rd --host-name=dc --option="tls enabled = no" >/tmp/prov.log 2>&1 || { tail -20 /tmp/prov.log; exit 1; }
samba-tool user create svc-opsgate Svc-Passw0rd1 >/dev/null
samba-tool user create anna Anna-Passw0rd1 --given-name=Anna --surname=Rossi >/dev/null
samba-tool user create bob Bob-Passw0rd1 >/dev/null
samba-tool user create off Off-Passw0rd1 >/dev/null; samba-tool user disable off >/dev/null
samba-tool group add "OpsGate Admins" >/dev/null; samba-tool group add Inner >/dev/null
samba-tool group addmembers Inner anna >/dev/null; samba-tool group addmembers "OpsGate Admins" Inner >/dev/null
echo READY
exec samba -i --debuglevel=1 --option="tls enabled = no"

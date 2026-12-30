FROM debian:trixie-slim
RUN apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends samba-ad-dc samba-dsdb-modules samba-ad-provision samba-vfs-modules winbind krb5-user ldap-utils libsasl2-modules-gssapi-mit python3-setproctitle >/dev/null && rm -f /etc/samba/smb.conf
COPY run.sh /run.sh
CMD ["sh","/run.sh"]

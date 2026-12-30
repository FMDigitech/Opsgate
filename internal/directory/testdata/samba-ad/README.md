# Kerberos test against a real domain controller

A throwaway Samba AD domain (`corp.test`) without a TLS certificate. From the repository root:

```sh
docker build -t opsgate-samba-test internal/directory/testdata/samba-ad
docker network create opsgate-krb-test
docker run -d --name opsgate-samba-test --privileged --hostname dc --network opsgate-krb-test --network-alias dc.corp.test opsgate-samba-test
# wait for READY in: docker logs opsgate-samba-test
docker run --rm --network opsgate-krb-test -e OPSGATE_TEST_AD=dc.corp.test -v "$PWD":/src -w /src golang:1.26-alpine go test -run KerberosLive -v ./internal/directory
docker rm -f opsgate-samba-test && docker network rm opsgate-krb-test
```

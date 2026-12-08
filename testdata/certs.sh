#!/bin/sh
# Generates a test CA and one server certificate per TLS service, for the
# integration stack. Idempotent: existing files are kept. Test-only keys.
set -eu
dir=$(cd "$(dirname "$0")" && pwd)/certs
name=$1 # pg or my
out=$dir/$name
mkdir -p "$out"
cd "$out"
if [ ! -f ca.key ]; then
	openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj "/CN=dbcli test CA ($name)" \
		-keyout ca.key -out ca.pem 2>/dev/null
fi
if [ ! -f server.crt ]; then
	openssl req -newkey rsa:2048 -nodes -subj "/CN=localhost" -keyout server.key -out server.csr 2>/dev/null
	printf 'subjectAltName=DNS:localhost\nextendedKeyUsage=serverAuth\n' > ext.cnf
	openssl x509 -req -in server.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 3650 \
		-extfile ext.cnf -out server.crt 2>/dev/null
	rm -f server.csr ext.cnf
fi
# The server process (uid 999 in the images) must read the key; it is a test key.
chmod 644 server.key server.crt ca.pem
echo "$out"

FROM docker.io/library/alpine:3.22
# Some distros' apparmor package ships a profile attached to /usr/bin/tinyproxy
# that only allows reading tinyproxy.conf. Rootless Podman containers don't get
# their own AppArmor namespace, so that profile would also confine this
# container and deny the filter file. Run tinyproxy from another path so the
# profile doesn't attach.
RUN apk add --no-cache tinyproxy \
 && cp /usr/bin/tinyproxy /usr/local/bin/claude-sandbox-proxy
COPY tinyproxy.conf allowlist /etc/tinyproxy/
CMD ["claude-sandbox-proxy", "-d", "-c", "/etc/tinyproxy/tinyproxy.conf"]

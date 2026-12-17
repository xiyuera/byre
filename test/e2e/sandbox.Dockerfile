# E2E sandbox: openssh, running as the same uid that logs in.
#
# byre's `workloads` backend drops ALL capabilities and offers no knob to add any. A root sshd cannot
# work under that: measured, in order -- `chroot("/var/empty"): Operation not permitted` (no SYS_CHROOT),
# `Failed to set euid` (no SETUID), and `Permission denied` reading a 0700 home as uid 0 (no
# DAC_OVERRIDE). The shipped claims template grants exactly those capabilities; this path cannot.
#
# The shape that works with zero capabilities is sshd and login user being the same uid: no privilege
# separation to a different user, no chroot, no cross-user read, and a port above 1024. openssh skips
# privsep when it is not root, which is what makes this possible.
FROM alpine:3.20

RUN apk add --no-cache openssh \
 && adduser -D -s /bin/sh sandbox \
 && mkdir -p /home/sandbox/.ssh /home/sandbox/etc \
 && chown -R sandbox:sandbox /home/sandbox

COPY keys/id_key.pub /home/sandbox/.ssh/authorized_keys

# Permissions while still root: chmod on a root-owned COPY target fails once the build has dropped to
# uid 1000, which is how the first attempt broke.
# chown first: COPY lands as root, and a root-owned 0600 file is unreadable to uid 1000.
RUN chown sandbox:sandbox /home/sandbox/.ssh/authorized_keys \
 && chmod 700 /home/sandbox/.ssh \
 && chmod 600 /home/sandbox/.ssh/authorized_keys

# Host key under the user's own home: /etc is root-owned and a 0600 file there is unreadable to this
# process without DAC_OVERRIDE. It is generated at container start, not baked into the image: AC6
# asserts that a replacement pod's *new* host key is accepted, and a key baked at build time would
# make every pod present the same key so the test passed without exercising rotation.
USER 1000:1000

EXPOSE 2222
# -D no daemon, -e log to stderr. Port 2222 because binding 22 needs CAP_NET_BIND_SERVICE.
CMD ["/bin/sh", "-c", "rm -f /home/sandbox/etc/ssh_host_ed25519_key /home/sandbox/etc/ssh_host_ed25519_key.pub && ssh-keygen -t ed25519 -N '' -f /home/sandbox/etc/ssh_host_ed25519_key -q && exec /usr/sbin/sshd -D -e -p 2222 -h /home/sandbox/etc/ssh_host_ed25519_key -o PidFile=/home/sandbox/etc/sshd.pid -o PermitRootLogin=no -o PasswordAuthentication=no -o PubkeyAuthentication=yes -o AllowUsers=sandbox -o UsePAM=no -o PrintMotd=no -o AllowTcpForwarding=yes"]

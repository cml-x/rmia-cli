# A server as a client would hand it over: Ubuntu 24.04 with systemd, SSH and a user with sudo.
# The same image runs the CLI on the client side, without systemd.
FROM ubuntu:24.04

RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      systemd systemd-sysv dbus openssh-server sudo curl ca-certificates \
      iproute2 iptables kmod ufw procps \
 && rm -rf /var/lib/apt/lists/* \
 && useradd -m -s /bin/bash rmia \
 && echo 'rmia ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/rmia \
 && chmod 440 /etc/sudoers.d/rmia \
 && install -d -m 700 -o rmia -g rmia /home/rmia/.ssh \
 && systemctl enable ssh

STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]

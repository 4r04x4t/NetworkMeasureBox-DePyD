"""UDP and TCP helper of fw-netns.sh --ports (brief RT-1043b5; adopted from the checker's harness).

listen OUTFILE PORT...      one dual-stack UDP and TCP listener per port; every datagram's text
                            is appended to OUTFILE as a line, every connection is accepted and closed
send SRC DST PORT TOKEN     one datagram TOKEN from SRC to DST:PORT; SRC and DST may carry
                            %INTERFACE (link-local IPv6)
"""
import select
import socket
import sys


def listen(outfile, ports):
    socks = []
    for port in ports:
        for kind in (socket.SOCK_DGRAM, socket.SOCK_STREAM):
            s = socket.socket(socket.AF_INET6, kind)
            s.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 0)
            s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            s.bind(("::", port))
            if kind == socket.SOCK_STREAM:
                s.listen(64)
            socks.append(s)
    with open(outfile, "a", buffering=1) as out:
        while True:
            ready, _, _ = select.select(socks, [], [])
            for s in ready:
                if s.type == socket.SOCK_DGRAM:
                    data, _ = s.recvfrom(2000)
                    out.write(data.decode("ascii", "replace") + "\n")
                else:
                    conn, _ = s.accept()
                    conn.close()


def send(src, dst, port, token):
    family = socket.AF_INET6 if ":" in dst else socket.AF_INET
    s = socket.socket(family, socket.SOCK_DGRAM)
    if "%" in src:
        host, ifname = src.split("%")
        index = socket.if_nametoindex(ifname)
        s.bind((host, 0, 0, index))
        s.sendto(token.encode(), (dst.split("%")[0], port, 0, index))
    else:
        s.bind((src, 0))
        s.sendto(token.encode(), (dst, port))


def main(argv):
    if len(argv) >= 4 and argv[1] == "listen":
        listen(argv[2], [int(p) for p in argv[3:]])
    elif len(argv) == 6 and argv[1] == "send":
        send(argv[2], argv[3], int(argv[4]), argv[5])
    else:
        sys.stderr.write("usage: fw-netns-udp.py listen OUTFILE PORT... | send SRC DST PORT TOKEN\n")
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))

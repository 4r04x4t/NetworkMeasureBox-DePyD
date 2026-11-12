# Phase 0 checks: where each runs and what proves it

The Phase 0 checks of the roadmap (`docs/DEPYTHONIZATION_ROADMAP.md@ad3758c`, lines 626-692) with the requirement id
and the owner that the register (`docs/requirements/`) gives each, and where it can run (brief F-05 section 7): "PC"
is a unit or harness test in the offline namespace, "guest" the QEMU guest of F-06 (one at a time, at most 512 MB),
"box" the Raspberry Pi 4 in P-13 only.

The last column is the evidence: `case:<group>/<name>` (a golden case under `cases/` that gates) or
`test:<folder>.<TestName>` (a Go test in that folder of the repository), joined by `; `; `—` while the owner package is
not accepted. Checked in every gate by `check_test.go`: the form (T-CASE-4: the roadmap line lies in the
requirement's source lines and the owner is the register's) and, for every package that `WORK_STATUS.md` marks
accepted, that the evidence exists and gates (T-P0-2, REQ-WP-0049). The owner of a row adds its evidence in the change
that gets the package accepted.

| Roadmap line | Requirement | Owner | PC | Guest (F-06) | Box (P-13) | Evidence |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| 628 | REQ-RM-1170 | P-11 | — | yes: Debian 13 image (I-06), install, units, dashboard | once before replacement | — |
| 629 | REQ-RM-1171 | C-01 | yes: generated files, cases 3.1, Python and native side by side | — | — | — |
| 630 | REQ-RM-1172 | C-01 | clamps and fallbacks as cases | services stay up, dashboard answers | — | — |
| 631 | REQ-RM-1173 | S-01 | native: yes (handlers with fakes); Python server only in the capture root, destructive routes excluded | full set against the installed build | — | — |
| 632 | REQ-RM-1174 | S-10 | yes: property cases, Python and native | — | — | — |
| 633 | REQ-RM-1175 | N-03 | parts with namespaces and fakes | yes: two NICs, standalone, mode_a, mode_b, auto and back | yes | — |
| 634 | REQ-RM-1176 | C-02 | snapshot logic with fakes | yes: kill QEMU during a test and a snapshot | reboot row of the checklist | — |
| 635 | REQ-RM-1177 | P-03 | confirmation refusal, unique password generation | yes: readable config after reset | — | — |
| 639 | REQ-RM-1178 | P-03 | yes | — | — | — |
| 639 | REQ-RM-1179 | C-08 | yes | — | — | — |
| 640 | REQ-RM-1180 | C-01 | yes (cases 3.1) | — | — | — |
| 641 | REQ-RM-1181 | N-01 | with fake sysfs and ip -j text | yes: mode_b with a client | — | — |
| 641 | REQ-RM-1182 | N-03 | with fake sysfs and ip -j text | yes: mode_b with a client | — | — |
| 641 | REQ-RM-1183 | M-03 | with fake sysfs and ip -j text | yes: mode_b with a client | — | — |
| 642 | REQ-RM-1184 | P-02 | sandbox test with throwaway paths | yes | — | — |
| 646 | REQ-RM-1185 | M-03 | counters faked | cross traffic between two namespaces or guests | Pi as bridge (not measured yet) | — |
| 646 | REQ-RM-1186 | M-03 | counters faked | cross traffic between two namespaces or guests | Pi as bridge (not measured yet) | — |
| 646 | REQ-RM-1187 | M-03 | counters faked | cross traffic between two namespaces or guests | Pi as bridge (not measured yet) | — |
| 650 | REQ-RM-1188 | M-03 | counters faked | cross traffic between two namespaces or guests | Pi as bridge (not measured yet) | — |
| 651 | REQ-RM-1189 | M-03 | counters faked | cross traffic between two namespaces or guests | Pi as bridge (not measured yet) | — |
| 652 | REQ-RM-1190 | M-03 | counters faked | cross traffic between two namespaces or guests | Pi as bridge (not measured yet) | — |
| 653 | REQ-RM-1191 | M-03 | counters faked | cross traffic between two namespaces or guests | Pi as bridge (not measured yet) | — |
| 654 | REQ-RM-1192 | M-03 | counters faked | cross traffic between two namespaces or guests | Pi as bridge (not measured yet) | — |
| 656 | REQ-RM-1193 | M-03 | counters faked | cross traffic between two namespaces or guests | Pi as bridge (not measured yet) | — |
| 660 | REQ-RM-1194 | M-03 | counters faked | cross traffic between two namespaces or guests | Pi as bridge (not measured yet) | — |
| 666 | REQ-RM-1195 | S-10 | yes (menu case, catalog test) | — | — | — |
| 667 | REQ-RM-1196 | S-10 | yes (menu case, catalog test) | — | — | — |
| 668 | REQ-RM-1197 | S-10 | yes (menu case, catalog test) | — | — | — |
| 669 | REQ-RM-1198 | S-10 | yes (menu case, catalog test) | — | — | — |
| 670 | REQ-RM-1199 | S-10 | yes (menu case, catalog test) | — | — | — |
| 672 | REQ-RM-1200 | S-10 | yes (menu case, catalog test) | — | — | — |
| 672 | REQ-RM-1201 | X2-01 | yes (menu case, catalog test) | — | — | — |
| 674 | REQ-RM-1202 | S-10 | yes (menu case, catalog test) | — | — | — |
| 674 | REQ-RM-1203 | S-10 | yes (menu case, catalog test) | — | — | — |
| 674 | REQ-RM-1204 | S-10 | yes (menu case, catalog test) | — | — | — |
| 674 | REQ-RM-1205 | S-10 | yes (menu case, catalog test) | — | — | — |
| 678 | REQ-RM-1206 | M-09 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 679 | REQ-RM-1207 | P-04 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 679 | REQ-RM-1208 | P-02 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 680 | REQ-RM-1209 | P-06 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 680 | REQ-RM-1210 | N-14 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 681 | REQ-RM-1211 | S-01 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 681 | REQ-RM-1212 | N-02 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 682 | REQ-RM-1213 | C-01 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 682 | REQ-RM-1214 | C-01 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 683 | REQ-RM-1215 | M-04 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 684 | REQ-RM-1216 | C-01 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 685 | REQ-RM-1217 | M-10 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 686 | REQ-RM-1218 | N-17 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 687 | REQ-RM-1219 | N-05 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 688 | REQ-RM-1220 | N-05 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 689 | REQ-RM-1221 | N-03 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 690 | REQ-RM-1222 | M-05 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 690 | REQ-RM-1223 | M-05 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 690 | REQ-RM-1224 | M-05 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 690 | REQ-RM-1225 | M-05 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |
| 691 | REQ-RM-1226 | M-05 | most as unit tests; packet socket and waits in namespaces (F-06) | dnsmasq, hostapd, pppd rows in a guest | Ookla rows only live | — |

Wi-Fi rows need `mac80211_hwsim`, which the development PC's WSL2 kernel does not have: they run in a guest whose
kernel carries it or on the box. Requirement texts: `docs/requirements/parts/roadmap-508-1034.md`.

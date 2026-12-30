# Literature notes

Five lines per source: problem, method, result, limitation, relation to dtnd.
"Read" means read in full by the author; "Used" means cited in an ADR from a
fetched copy, but still to be read in full.

## Standards

| Source | Status | Used in |
| --- | --- | --- |
| [RFC 9171](https://datatracker.ietf.org/doc/draft-ietf-dtn-bpbis/17/) Bundle Protocol v7 | Used | ADR 0007 |
| [RFC 9174](https://www.rfc-editor.org/rfc/rfc9174.html) TCP convergence layer v4 | Used | ADR 0003 |
| [RFC 7122](https://www.rfc-editor.org/rfc/rfc7122.html) Datagram convergence layers | Used | ADR 0003 |
| [RFC 5326](https://www.rfc-editor.org/rfc/rfc5326.html) Licklider Transmission Protocol | Used | ADR 0003 |
| [RFC 8085](https://www.rfc-editor.org/rfc/rfc8085.html) UDP usage guidelines | Used | ADR 0003, 0004 |
| [RFC 9119](https://www.rfc-editor.org/rfc/rfc9119.html) Multicast over IEEE 802 wireless | Used | ADR 0004 |
| [RFC 9180](https://ftp.nic.ad.jp/in-notes/rfc9180.txt) HPKE | Used | ADR 0006 |
| [RFC 9173](https://ftp.kaist.ac.kr/rfc/rfc9173.pdf) BPSec default security contexts | Used | ADR 0006 |
| RFC 4838 DTN architecture | To read | Background chapter |

## Papers

| Source | Status | Used in |
| --- | --- | --- |
| [Vahdat & Becker, Epidemic Routing for Partially-Connected Ad Hoc Networks, Duke Univ.](https://cseweb.ucsd.edu/~vahdat/papers/epidemic.pdf) | Used | ADR 0009 |
| [Spyropoulos, Psounis, Raghavendra, Efficient Routing in Intermittently Connected Mobile Networks: The Multiple-Copy Case, IEEE/ACM ToN 16(1), 2008](https://www.cs.uoi.gr/~epap/L05/downloads/lt/spyropoulos-multi.pdf) | Used | ADR 0009 |
| [Zhang, Neglia, Kurose, Towsley, Performance Modeling of Epidemic Routing, NETWORKING 2006; journal version Computer Networks 51(10), 2007](https://storm.cis.fordham.edu/~zhang/papers/Zhang05_epidemic.pdf) | Used (§2.3-2.4 read) | ADR 0011 |
| Haas & Small, A New Networking Model for Biological Applications of Ad Hoc Sensor Networks, IEEE/ACM ToN 14(1), 2006 | To read | ADR 0011 (origin of the recovery schemes, via Zhang et al.) |
| [Mathis, Semke, Mahdavi, Ott, The Macroscopic Behavior of the TCP Congestion Avoidance Algorithm, CCR 27(3), 1997](https://courses.cs.duke.edu/fall24/compsci514/readings/mathis-tcpmodel-ccr97.pdf) | Used | ADR 0003 |
| K. Fall, A Delay-Tolerant Network Architecture for Challenged Internets, SIGCOMM 2003 | To read | Introduction |
| Keränen et al., The ONE Simulator for DTN Protocol Evaluation, 2009 | To read | Metrics (Phase 4) |
| Bhattacharjee et al., Priority-enhanced PRoPHET over DTN, 2016 | To read | Closest related work |
| Rosas et al., Context-aware self-adaptive routing for DTN in disasters, 2020 | To read | Design 2 |
| Chakrabarti, Data security in DTN in post-disaster management, 2021 | To read | Compare with ADR 0006 |
| iSecure, secure P2P post-disaster communication over DTN, 2019 | To read | Compare with ADR 0006 |
| DPDRM, energy-efficient smartphone DTN resource management, 2018 | To read | Lightweight-daemon argument |

Note: the roadmap doc cites the 2005 Spray-and-Wait workshop paper; every
result quoted in the ADRs comes from the 2008 journal version above, so cite that one.

## Notes

<!-- Template, one block per source:
### Short name
- Problem:
- Method:
- Result:
- Limitation:
- Relation to dtnd:
-->

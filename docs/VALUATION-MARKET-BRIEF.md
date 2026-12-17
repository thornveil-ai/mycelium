# Mycelium — Valuation & Market Brief

*Researched May 2026. Figures flagged **[H]** hard-sourced or **[E]** estimated/derived framing. A sober peer/investor read, not a pitch — no guaranteed price.*

## Bottom line on value


## 1. TAM / SAM

| Market | Size (year) | Forecast | CAGR | Conf | Source |
|---|---|---|---|---|---|
| Edge AI (software+systems) | $11.8B (2025) | $56.8B by 2030 | 36.9% | [H] | BCC Research, Oct 2025 |
| Edge AI (alt) | $25.65B (2025) | $165B by 2035 | 20.5% | [H] | Precedence Research |
| Edge AI (alt) | $54B (2024) | $157B by 2030 | 19% | [H] | STL Partners |
| Decentralized AI compute | $12.2B (2024) | $39.5B by 2033 | ~14% | [E] | io.net/IdeaUsher |
| DePIN compute (addressable) | — | $73-100B by 2030 | — | [E] | Janction DePIN map 2025 |
| Confidential computing | $5.6-24B (2024-25) | $102-154B by 2030 | 25-64% | [E] | TechSci / Grand View |
| **DoD CJADC2 / Mission Command Apps** | $103M (FY25) → $240M (FY26) → **>$2B (FY27)** | >$1.9B/yr FY28-31 | — | [H] | DefenseScoop, May 2026 |
| Maven Smart System (FY27 alone) | >$1.5B | — | — | [H] | DefenseScoop, May 2026 |

**SAM read:** not the whole edge-AI TAM — it's (a) the DDIL/tactical-edge slice of CJADC2 where survivability is procured (low-hundreds-$M/yr today, scaling with the >$2B FY27 line), and (b) the niche of decentralized inference where trust/observability, not price, is the buy criterion.

## 2. Comparables

### Decentralized / distributed compute (functional comps)
| Company | Last valuation / round | Year | Conf |
|---|---|---|---|
| io.net | $1B token val, $30M Series A; ~$20M+ annualized on-chain rev | 2024/25 | [H] |
| Nous Research (Psyche) | ~$1B val, $50M Series A (Paradigm) | 2025 | [H] |
| Gensyn | $43M Series A (a16z); token FDV $100M-$1B reported | 2023-25 | [H]/[E] |
| Prime Intellect | $15M Series A (Founders Fund) | 2025 | [H] |
| Hyperbolic Labs | $12M Series A; $20M total | 2024 | [H] |
| Akash Network | ~$224-234M mkt cap (AKT) | 2025-26 | [H] |

### Mesh networking (architectural comp — "Tailscale for compute")
| Company | Last valuation / round | Year | Conf |
|---|---|---|---|
| **Tailscale** | **$1.45B post, $160M Series C; $45.2M ARR (~32x), 20k paid customers** | 2025 | [H] |

### Defense AI
| Company | Last valuation / round | Year | Conf |
|---|---|---|---|
| Anduril (Lattice mesh) | $30.5B, $2.5B Series G; ~$1B 2024 rev | 2025 | [H] |
| Palantir (Maven) | ~$375-430B mkt cap; US gov rev +52% YoY | 2025 | [H] |
| Scale AI | $29B (Meta bought 49% for $14.3B) | 2025 | [H] |
| Vannevar Labs | $575M Series B ($75M); $80M 2024 rev | 2023/24 | [H] |

## 3. Acquisition comps
| Deal | Size | Year | Conf |
|---|---|---|---|
| Redwire → Edge Autonomy (defense edge autonomy) | $925M EV | Jan 2025 | [H] |
| Meta → Scale AI (49%) | $14.3B (≈$29B implied) | Jun 2025 | [H] |
| Air/Land/Sea/Space defense M&A | 73 deals, +35.2% YoY | 2025 | [H] |

**Multiples anchor:** AI-infra fundraising medians ~25-30x EV/rev; seed-stage AI 10-25x; late-stage core-infra 40-50x (vs ~6x public SaaS). These only matter to Mycelium *after* revenue.

## 4. What drives THIS asset's value

- **The differentiator (real):** a direct search for anyone selling "observable convergence / provable survivability as a product" turned up the generic category language (ZKML, federated learning, "no SPOF" marketing, academic resilient-inference like Lattica) but **no commercial product selling a live, watchable convergence/survivability gauge** as the headline. Confidence [E] (absence-of-evidence), but the search was direct. This is the best value lever and the natural core of the trade-secret protection.
- **Defense fit:** DDIL/CJADC2 buyers have an explicit, budgeted need for resilient processing surviving disconnection — exactly what the observability layer proves. Edge-inference competitors (Latent AI, Dark Hive, Ditto) don't sell *provable mesh survivability/agreement*; Anduril's Lattice is the closest mesh analog but closed/vertically integrated, not an installable trust-diverse pool.

**Risks / discounts (apply hard):** pre-revenue (biggest); single-founder (explicit VC discount); unproven at scale (3-5 node demo ≠ 1000-node mesh); **defend the trade-secret rigorously (NDA-gated disclosure, access controls) since public disclosure destroys it**; commodity gravity (if sold as "cheaper inference" it loses to io.net/Akash on price — position on trust/survivability only).

## 5. Valuation framings (ranges, with assumptions — framings, not appraisals)

**(a) Acqui-hire / IP deal — $0.5M-3M [E].** Founder + working codebase + protected trade-secret IP + documented SOCOM interest, no revenue. Without protected, documented IP, skew to bottom (talent hire). With well-documented trade secrets + defense sponsor letter, top or slightly above.



**Synthesis:** *"As a pre-revenue trade-secret asset, ~$1-6M depending on IP filing and defense pull; as a seed company with a demo + co-founder, $8-15M pre-money is in range against 2025 defense-tech benchmarks; the moonshot is the observability layer becoming the category-defining 'survivability proof' that price-competing comps (raised at ~$1B) structurally lack."*

## 6. Metrics that matter (the one-pager)

**Technical (prove the moat):**
1. **Survivability k** — Menger k-connectivity floor under node loss ("operational with any k-1 removed"). *Lead with this.*
2. **Convergence time / λ₂ bound** — measured time-to-agreement + the spectral bound guaranteeing it, on a live gauge.
3. **Divergence-energy under attack** — gauge value during induced partition/Byzantine node — proof it detects and rejects divergence.
4. **Scale demonstrated** — heterogeneous nodes (laptop→phone→GPU) pooled to run a model no single node could (model size vs largest single-node capacity).
5. **Cost-per-token vs centralized** — *secondary* "also cheaper" point only; never the headline (don't enter the price war). Peers cite 75-90% savings — match, don't lead.
6. **DDIL recovery** — time to re-converge after a forced disconnect (the defense buy-trigger).

**Market (make value legible):**
1. SAM you can actually serve (DDIL/CJADC2 survivability + trust-sensitive commercial inference) — not the whole edge TAM.
2. Comparable valuations (~$1B token vals for price-competing peers; $1.45B Tailscale on $45M ARR; $30.5B Anduril closed defense-mesh).
4. Budget tailwind: CJADC2 line $240M (FY26) → >$2B (FY27).
5. IP posture: observability method held as a documented trade secret (NDA-gated) — kept confidential as an acquirable asset.

### Confidence summary
- **[E]:** all Mycelium valuation framings (no transaction exists), DePIN/decentralized TAMs (firms disagree, often crypto-sourced — directional), confidential-computing CAGR (8-64% spread too wide), the "no competitor sells observable convergence" finding (direct search, absence-of-evidence).
- **Biggest caveat:** decentralized-compute comps are largely **token** valuations (FDV) — NOT equivalent to equity. Don't equate Mycelium equity to a $1B token FDV.

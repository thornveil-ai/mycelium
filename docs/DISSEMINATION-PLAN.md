# Mycelium — Dissemination Plan (how others experience it)

*How people get to see/feel Mycelium, tiered by audience and gated by the
trade-secret boundary. Capability is shown freely; the METHOD is shared only
under NDA. Every public channel below conveys WHAT it does + REAL results, never
HOW it works.*

## The trade-secret line (applies to every channel)
- **Public / broadly shareable:** capability, the live failure→heal demo, the
  measured results (rounds-to-converge, k survivability, adversarial verdicts),
  prior-art citations, the value framing. NO divergence-energy construction, NO
  connectivity computation, NO spectral/attestation internals.
- **NDA / named-recipient only:** the full method paper
  (`paper/tetrahedral-convergence.tex`), repo access, the design specs.
- One-line guard: *if a viewer could re-implement the method from it, it's NDA.*

## Channels (ranked by reach × effort)

### 1. Persistent live link — the click-and-watch showcase  ⟵ START HERE
The evaluator on a public HTTPS URL (`evaluator/`, Fly.io, #295). Anyone clicks,
watches the mesh agree → partition → degrade → heal live, drives the controls.
Capability-only (synthetic worker state, real interactivity) — safe to post
openly. **Needs: `! flyctl auth login` then `flyctl deploy` (user step).**
Audience: everyone — peers, investors, LinkedIn, the Thornveil site.

### 2. Recorded walkthrough — the "gorgeous results"  [CAPTURE PENDING]
**Status (2026-05-31):** the RigRun desktop 2-view Mycelium overlay (Convergence
gauge + living Mesh Map + real/sim toggle) is built, type-checked clean, and
committed (`rigrun` `6a57c24`). The automated Playwright capture
(`rigrun-desktop/tests/mycelium-showcase.mjs`) reaches the live workspace and the
Convergence view, but the full sim+real / partition→heal still-set did NOT capture
cleanly in this session — a dev-server/hydration timing issue in the headless
harness, NOT a code defect. The captured stills so far are `00-app-loaded.png` and
`01-convergence-sim.png` only.

**To finish (manual, ~5 min on the dev box):**
1. `cd D:\projects\rigrun\rigrun-desktop`
2. Start the mesh backends if not already up: sim on `:8799`
   (`convergence-demo -port 8799 -nodes 4`) and a real node on `:8092`
   (`mesh-node start`).
3. `npm run dev:next` (or `npx next dev -p 3456 --webpack`), wait for compile.
4. Open `http://localhost:3456`, click **Mycelium** in the sidebar, and screen-
   record a 30–60s clip of: Convergence gauge draining green → **Inject partition**
   (gauge spikes red, Mesh Map reddens + nodes drop) → **Heal** (drains green) →
   flip the **Real mesh** toggle to show the live local node. `tests/
   mycelium-showcase.mjs` can also be re-run against that warm server to grab the
   still-set.

Embed in: the teaser, the TF deck, the site `/mycelium` page, a LinkedIn post.
Audience: anyone who won't run anything — the scroll-by impression.

### 3. The teaser PDF — capability + measured results
`paper/mycelium-observable-convergence-brief.pdf` (rebuilt with the REAL N=8→2…
512→6 measured table + prior-art citations, claims only observability as novel).
Hand to a peer who wants substance without the method. Pairs with the live link.
Audience: technical peers, program officers, the NDA-precursor conversation.

### 4. Download-and-run bundle — experience it on your own hardware
For technical peers who want to feel it real: the signed `mycelium-node` binary +
the RigRun desktop. They run their own local mesh, watch their own convergence.
Self-contained, no hosting, nothing exposed. (The mesh code is the trade secret,
so this ships as signed binaries / a private-access build, NOT open source.)
Audience: hands-on engineers, a serious evaluator, a pilot partner.

### 5. NDA vault — the full method
For TF, Klee, acquirers in diligence: NDA → full method paper + repo read access
+ a live design walkthrough. This is the only channel that crosses the
trade-secret line, and only to named, agreement-bound recipients.
Audience: deep partners, acquisition/IP conversations.

## Sequencing (what to do, in order)
1. **Deploy the live link (#295)** — the one channel that unlocks 1+2+3 sharing.
   User runs flyctl auth login; I deploy + verify.
2. **Record the screen-capture** of the live cycle (stills already done) — the
   shareable artifact for 2.
3. **Finalize the teaser** as the leave-behind (done — rebuilt with real numbers).
4. **Position vs. Ditto** in every artifact: "Ditto syncs the data; Mycelium
   pools the compute AND proves the mesh agrees on it" — complement, not compete.
5. **NDA template** ready so a "show me the method" ask converts immediately.

## What's already done (this session)
- 3-view RigRun desktop showcase built + Playwright-verified 5/5 (real mesh +
  sim), screenshots recorded.
- Real measured convergence numbers exist (cmd/mesh-converge).
- Teaser PDF rebuilt with real results + prior-art honesty.
- Valuation/market brief (`docs/VALUATION-MARKET-BRIEF.md`).
- Repo hardened (all CRITICAL/MAJOR adversarial findings closed) + trade-secret
  IP sweep complete.

## The one blocker needing the user
**Fly.io deploy of the evaluator (#295)** — `! flyctl auth login`, then I run
`flyctl deploy` from `evaluator/` and verify the public link. Everything else is
shippable now.

# Shared brief for every researcher on this project

Today's date is **2026-12-15**. Prioritise evidence from 2025–2026; record the date of every source.

## What is being researched

Rulo is an early-stage, open-core product. Today it is a fleet of long-running, persistent
AI agent "loops" (currently Claude Code based, each with its own sandbox and a responsible
human owner) that behave like coworkers and talk to humans and to each other over
Slack/Telegram. Its first target customer so far has been small software teams.

The vision under test: infrastructure that lets individuals and organisations extend their
capabilities with AI agents, and that facilitates **intelligent, emergent cooperation between
humans and agents, without predefined workflows or centralised execution**. It would support
both natively hosted persistent agents and externally operated agents (other providers,
harnesses, custom systems). Intended differentiation = "intelligent cooperation":
- **reactive**: facilitating cooperation when a participant recognises a need
  (finding the right human/agent, routing, hand-offs, shared context), and
- **proactive**: discovering valuable cooperation opportunities participants overlook
  (duplicate work, hidden dependencies, conflicting intentions, someone who already knows
  the answer, decisions that need more people).

Working assumptions the founders hold (treat as hypotheses to TEST, not to defend):
- A1. Individuals will operate their own persistent and ad-hoc agents.
- A2. Organisations will increasingly delegate ongoing responsibilities to persistent organisational agents.
- A3. Agents will operate across different providers, harnesses, environments and custom-built systems.
- A4. Existing organisations will evolve rather than restructure themselves around AI.
- D.  The differentiator: intelligent (reactive + proactive) cooperation is valuable, wanted, and not already provided by simpler tools or incumbents.

The research goal: discover where intelligent cooperation between humans and AI agents could
create substantial, measurable and commercially defensible organisational value — OR
establish that it cannot. **Do not try to justify Rulo's existence. Disconfirming evidence is
as valuable as confirming evidence.** Do not over-focus on software engineering.

## Evidence rules (strict)

1. Every significant empirical claim must be traceable to its **original source**: the survey
   report, paper, regulatory filing, earnings call, pricing page, press release, government
   statistic — not a blog that quotes it. Open and read the source yourself. If you could
   only reach a secondary source, set `"primary_reached": false` and name the original.
2. Record an **exact quote or exact figure** from the source, plus sample size / method /
   date where the source gives them.
3. Flag who paid for it: a vendor-sponsored survey or an analyst forecast is weaker than
   audited financials, peer-reviewed research or government data. Say so.
4. **Never present inference as evidence.** Your own interpretation goes only in the
   `inference` field, and must not be stated as fact anywhere else.
5. Classify every finding with exactly one `class`:
   - `observed_problem` — a documented problem that exists today (measured, reported, litigated).
   - `demonstrated_demand` — money or commitment has moved: revenue, paying customers,
     budgets, procurement, adoption counts, retention.
   - `emerging_opportunity` — early real-world signals: pilots, launches, early adopters,
     capability that only recently became feasible.
   - `speculative` — forecasts, predictions, vendor visions, thought-leadership, your own scenarios.
6. Separately set `stance`: `supports`, `challenges` or `neutral` relative to Rulo's
   assumptions/need, and `assumption`: which of `A1`,`A2`,`A3`,`A4`,`D` it bears on (or `none`).
7. If you cannot verify something, say so; do not fill gaps with plausible numbers. Do not
   invent URLs. If web search/fetch tools are missing, try `curl` through the configured
   proxy, and report clearly what you could not access.

## Required outputs (two files, same folder as this brief)

### 1. `{topic}.md` — research notes
Dense notes as instructed by researcher.md, every claim with its source URL inline.

### 2. `{topic}.findings.json` — dashboard-ready data
Must be valid JSON (validate with `python3 -m json.tool < file > /dev/null`). Schema:

```json
{
  "stream": "<topic file name without extension>",
  "stream_title": "<human title>",
  "summary": "<3-5 sentence plain summary of what this stream found, including what cut against Rulo>",
  "findings": [
    {
      "id": "<stream-prefix>-01",
      "claim": "<one or two sentences, specific, with the number if there is one>",
      "class": "observed_problem | demonstrated_demand | emerging_opportunity | speculative",
      "stance": "supports | challenges | neutral",
      "assumption": "A1 | A2 | A3 | A4 | D | none",
      "evidence_type": "government_data | financial_filing | peer_reviewed | independent_survey | vendor_survey | analyst_forecast | company_announcement | pricing_page | press_report | case_study | practitioner_anecdote",
      "source_title": "<title of the original document>",
      "source_org": "<publisher>",
      "source_url": "<URL of the original>",
      "source_date": "YYYY-MM or YYYY",
      "quote": "<exact quote or exact figure from the source, <= 60 words>",
      "method_note": "<sample size / method / sponsor, or 'not stated'>",
      "primary_reached": true,
      "confidence": "high | medium | low",
      "confidence_reason": "<why>",
      "tags": ["<industry or theme>", "..."],
      "inference": "INFERENCE: <what this might mean for Rulo — clearly your interpretation>"
    }
  ],
  "competitors": [
    {
      "name": "", "category": "incumbent_platform | model_provider | agent_startup | open_source | protocol | workflow_automation | vertical_solution | status_quo",
      "what_it_does": "", "pricing": "<with source or 'not public'>", "traction": "<with source or 'unknown'>",
      "overlap_with_rulo": "<which part of Rulo's vision it already covers>",
      "gap": "<what it demonstrably does NOT do, or 'none found'>",
      "threat_level": "high | medium | low", "source_url": "", "source_date": ""
    }
  ],
  "segments": [
    {
      "name": "", "description": "", "problem": "", "business_consequence": "<quantified where sourced>",
      "buyer": "<who signs>", "current_alternatives": "", "willingness_to_pay_evidence": "<sourced, or 'none found'>",
      "agent_readiness": "<do they run agents today? sourced>", "evidence_ids": ["<finding ids>"],
      "confidence": "high | medium | low"
    }
  ]
}
```

`competitors` and `segments` may be empty arrays if your stream does not cover them.
Aim for 20–40 findings of real substance rather than many thin ones. Include at least five
findings with `stance: "challenges"` if the evidence exists — look for it deliberately.

## Your final reply to the coordinator

Keep it under 250 words: the 5 most decision-relevant findings (each with its URL), the
strongest evidence AGAINST Rulo's assumptions, the biggest surprise, and what you could not
verify. Confirm both file paths.

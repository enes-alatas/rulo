# Verticals: financial services, professional services, public sector, SMBs — coordination failures, existing solutions and AI-agent adoption (2025–2026)

> **Read this first — access limits that shape everything below (2026-12-15).**
> 1. **No source document could be opened in full.** WebFetch and `curl` were refused by this session's network policy for every host tried (www.bankofengland.co.uk, www.finra.org, www.gao.gov, resources.fenergo.com, pulse2.com — proxy: "this session's network settings don't allow this host"). I did not try to work around it.
> 2. **The shared web-search budget ran out after 20 of my searches** (limit of 200 per turn across all agents). Twelve planned searches for professional services, the public sector, SMBs and cross-organisation agent interaction were never run.
> 3. Consequently every figure below comes from **search-tool excerpts**. Where the excerpt was of the original publisher's own page I label it **[publisher excerpt]**; where it was of a press or blog report I label it **[secondary]** and name the original. Quotes are *as returned by the search tool*, not checked against the full document. In the JSON, `primary_reached` is `false` for every finding for this reason; `method_note` starts with `ACCESS=publisher_excerpt` or `ACCESS=secondary` so the two can be told apart.
> 4. Coverage is therefore uneven: **financial services is reasonably covered; professional services partly; public sector and SMBs thinly.** The Gaps sections say exactly what is missing. Nothing has been filled in from memory.

## 1. Financial services and insurance: cost of silos and hand-offs; where agents are in production; tolerance for emergent cooperation

### Takeaway
Agents are in production at most large UK-regulated firms and at named US banks, but almost entirely as decision support inside firm-built, human-approved, logged workflows; regulators (BoE/FCA, FINRA) explicitly name autonomy, scope creep and auditability as risks, and firms do not expect agents to take consequential actions. The one quantified hand-off problem I could source (KYC/onboarding) rests on a vendor survey.

### Cited Findings
**Regulator data on what firms actually run**
- BoE/FCA 2026 survey (published late October 2026): "86% of respondents reported using artificial intelligence (AI), up from 75% in 2024." [publisher excerpt] — [Bank of England, Artificial intelligence in UK financial services – 2026](https://www.bankofengland.co.uk/report/2026/artificial-intelligence-in-uk-financial-services-2026); publication date per [Lewis Silkin, 30 Oct 2026](https://www.lewissilkin.com/insights/2026/10/30/key-lessons-from-the-bank-of-england-and-fcas-2026-survey-102o6yl)
- Same survey, agent autonomy: "80% of respondents reported having AI agents deployed for decision support, 46% reported having agents deployed with constrained execution, 22% reported having agents deployed with conditional autonomy, and only 2% reported having agents deployed with broad autonomy." [publisher excerpt]. **Base is ambiguous in the excerpt** (all respondents, or only those running agents) — [Bank of England 2026 survey](https://www.bankofengland.co.uk/report/2026/artificial-intelligence-in-uk-financial-services-2026)
- Same survey, consequential actions: "Even including planned deployment over the next 12 months, no more than 9% of respondents expected agents to approve or decline customer outcomes, execute trades or place orders, initiate payments, or change limits." [publisher excerpt] — [Bank of England 2026 survey](https://www.bankofengland.co.uk/report/2026/artificial-intelligence-in-uk-financial-services-2026)
- Same survey, governance: 94% of respondents reported firmwide AI policies, principles or standards; 84% reported centralised AI/model-risk governance fora; human approval, pre-deployment review and vendor due diligence were each reported by more than 90%; controls before deployment were more common than monitoring after deployment. [publisher excerpt] — [Bank of England 2026 survey](https://www.bankofengland.co.uk/report/2026/artificial-intelligence-in-uk-financial-services-2026)
- **Conflict between two Bank documents:** the November 2026 Financial Stability Report is reported as describing the survey as "80% having deployed AI agents and 94% expecting to do so within 12 months", whereas the survey text gives 14% planning deployment in the next 12 months and uses 94% for firms with at least one AI system in production. I could not open either to resolve it. — [BoE Financial Stability Report, Nov 2026](https://www.bankofengland.co.uk/financial-stability-report/2026/november-2026); contradicted by [BoE 2026 survey](https://www.bankofengland.co.uk/report/2026/artificial-intelligence-in-uk-financial-services-2026)
- BoE/FCA 2024 survey (published 21 Nov 2024) baseline: 75% of firms using AI, a further 10% planning to within three years; "55% [of all AI use cases] have some degree of automated decision-making", 24% of those semi-autonomous; "Only 2% of use cases have fully autonomous decision-making." [publisher excerpt]. The two "2%" figures (2024 use cases, 2026 agents) measure different things. — [Bank of England, AI in UK financial services – 2024](https://www.bankofengland.co.uk/report/2024/artificial-intelligence-in-uk-financial-services-2024)

**Regulator stance on agents**
- FINRA 2026 Annual Regulatory Oversight Report (9 Dec 2025), "Emerging Trends in GenAI: Agents": risks listed include autonomy (agents acting without human validation), scope — "Agents may act beyond the user's actual or intended scope and authority" — and auditability — "Complicated, multi-step agent reasoning tasks can make outcomes difficult to trace or explain, complicating auditability." Suggested considerations: human-in-the-loop oversight, tracking and logging agent actions and decisions, guardrails restricting agent behaviour; supervisory processes "may need to be specific to the type and scope of the AI agent". [publisher excerpt] — [FINRA, GenAI: Continuing and Emerging Trends](https://www.finra.org/rules-guidance/guidance/reports/2026-finra-annual-regulatory-oversight-report/gen-ai); [FINRA press release](https://www.finra.org/media-center/newsreleases/2025/finra-publishes-2026-regulatory-oversight-report-empower-member-firm)
- FINRA 2027 report (published December 2026): "many firms are also beginning to deploy AI agents capable of autonomously completing tasks with minimal human intervention." [publisher excerpt; the 2027 GenAI section itself was not retrieved] — [FINRA 2027 report press release](https://www.finra.org/media-center/newsreleases/2026/finra-publishes-2027-regulatory-oversight-report-help-firms-enhance)
- US model-risk guidance was replaced on 17 April 2026: OCC Bulletin 2026-13 / Federal Reserve SR 26-2 rescind OCC 2011-12 and SR 11-7; the new text is principles-based and **does not itself address generative or agentic AI** — the agencies said they plan a request for information on banks' use of AI "including generative and agentic AI". [publisher excerpt for the bulletin; detail from law-firm summaries] — [OCC Bulletin 2026-13](https://www.occ.gov/news-issuances/bulletins/2026/bulletin-2026-13.html); [Orrick, Apr 2026](https://www.orrick.com/de-DE/Insights/2026/04/Agencies-Overhaul-Model-Risk-Management-Guidance-for-Banks-Heres-What-Changed)
- FSB, "Monitoring Adoption of AI and Related Vulnerabilities in the Financial Sector" (10 Oct 2025) proposes indicators for criticality, concentration and substitutability of AI service providers and flags data gaps; a later FSB "sound practices" report (dated 15 Oct 2026 in results) reportedly says practices for agents are still early. [publisher excerpt for 2025; secondary only for 2026] — [FSB, 10 Oct 2025](https://www.fsb.org/2025/10/fsb-outlines-next-steps-for-authorities-on-ai-monitoring/)

**Quantified hand-off cost (vendor evidence — weak)**
- Fenergo (KYC software vendor) survey of 600 senior decision-makers at banks, asset managers and fund administrators, fielded August 2025: 70% of firms lost clients in the past year to inefficient onboarding (67% in 2024, 48% in 2023); average onboarding abandonment "just over 10%"; average annual AML/KYC operations spend US$72.9m per firm (UK US$78.4m, US US$72.2m, Singapore US$68.2m); reported use of advanced AI in KYC/AML rose from 42% (2024) to 82% (2025) yet automation of periodic KYC reviews averages roughly a third. [publisher excerpt]. Fenergo's own blog gives the 2024 baseline as 63%, not 67% — an internal inconsistency. — [Fenergo press release, Oct 2025](https://www.fenergo.com/newsroom/global-financial-institutions-struggle-with-rising-client-losses-and-compliance-costs-as-ai-adoption-increases-fenergo); [Fenergo blog](https://resources.fenergo.com/blogs/a-fresh-lens-on-fincrime-operations-the-2025-industry-report)

**Named production deployments**
- BNY: management said on the Q4 2025 earnings call that it deployed more than 130 "digital employees" in 2025, described as multi-agent capabilities for tasks such as payment validation and code remediation; a February 2026 report gives 134 alongside roughly 48,100 human staff; Forrester says the count was 70 less than a year earlier; each has its own login and email (CEO Robin Vince); the in-house Eliza platform orchestrates them and had 96% employee adoption in H1 2025. [secondary — original is the BNY earnings call transcript] — [InvestmentNews, Feb 2026](https://www.investmentnews.com/wirehouses/bny-goldman-double-down-on-tech-with-digital-employees-and-ai-agents/265198); [Axios, 17 Oct 2025](https://www.axios.com/2025/10/17/ai-wall-street-digital-workers); [Forrester blog](https://forrester.com/blogs/bny-built-its-digital-workforce-backward-and-its-working); [Fortune, 29 Sep 2025](https://fortune.com/2025/09/29/bny-unveils-updated-eliza-platform-as-it-touts-that-majority-of-employees-use-ai-tools-daily/)
- Citi: Stylus Workspaces (in-house platform, Gemini and Claude models) gained agentic features in September 2025 with a 5,000-employee agent pilot; a 2026 Citi article says it has rolled out to more than 180,000 people; Citi introduced "Arc" in April 2026 to deploy embedded agents across business lines. No outcome metrics found. [publisher excerpt] — [Citi press release, Sep 2025](https://www.citigroup.com/global/news/press-release/2025/citi-unveils-citi-stylus-workspaces-agentic-ai-turbocharging-productivity); [Citi Perspectives, 2026](https://www.citigroup.com/global/news/perspectives/2026/competitive-differentiator-david-griffiths-building-worlds-most-ai-empowered-financial-institution)
- Goldman Sachs: CIO Marco Argenti told CNBC (Feb 2026) that Anthropic engineers had been embedded for about six months building Claude-based agents for trade and transaction accounting and client due diligence/onboarding; the firm was "in the early stages"; "we're injecting capacity". A Forrester analyst quoted by American Banker: "In trade accounting specifically, many outputs are deterministically verifiable." [secondary — original is the CNBC interview] — [American Banker, Feb 2026](https://www.americanbanker.com/news/goldman-equips-ai-agents-do-trade-accounting-onboarding)
- JPMorgan: plans (2026) for upgraded agents that "can operate autonomously for hours at a time"; chief analytics officer Derek Waldron describes agents moving from single-step tasks to coordinating multi-software workflows; current tools are credited with a 20% increase in private-banking gross sales and up to 50% more client coverage per banker. [secondary] — [InvestmentNews](https://www.investmentnews.com/transformation/jpmorgans-new-ai-agents-can-work-for-hours-without-human-input/266944); [eMarketer](https://www.emarketer.com/content/jpmorgan-agentic-ai-ambitions-trust)
- Allianz "Project Nemo" (launched Australia, July 2025; Allianz article 3 Nov 2025): seven specialised agents (planning, coverage check, weather validation, fraud screening, payout calculation, audit) for food-spoilage claims below $500 (Australian market; currency not stated in the excerpt); Allianz reports an 80% reduction in processing and settlement time; **a human makes the final payout decision — none of the agents can pay a claim.** [publisher excerpt] — [Allianz, 3 Nov 2025](https://allianz.com/en/mediacenter/news/articles/251103-when-the-storm-clears-so-should-the-claim-queue.html)
- Lemonade: Q1 2026 shareholder letter says AI-powered automation drives LAE ratios of ~4% and in-force premium per employee of just over US$1 million; Insurance Journal reports a Q2 2026 LAE ratio of about 5% against an industry average near 9%, with in-force premium up 32% to about US$1.4bn. The 4% vs 5% discrepancy is unresolved. [publisher excerpt for Q1; secondary for Q2] — [Lemonade Q1 2026 shareholder letter](https://www.lemonade.com/investor-relations-bo/wp-content/uploads/docs/LMND-Shareholder-Letter-Q1-2026.pdf); [Insurance Journal, 30 Jul 2026](https://www.insurancejournal.com/news/national/2026/07/30/879588.htm)
- Klarna: CEO Sebastian Siemiatkowski told Bloomberg (8 May 2025) that cost "unfortunately seems to have been a too predominant evaluation factor", producing "lower quality", and Klarna began recruiting human agents again, after claiming in 2024 that its chatbot did the work of about 700 agents. Klarna disputes "reversal": CMSWire reports the CEO saying AI is being given more work, with humans for higher-end conversations. [secondary] — [Bloomberg, 8 May 2025](https://www.bloomberg.com/news/articles/2025-05-08/klarna-turns-from-ai-to-real-person-customer-service); disputed by [CMSWire](https://www.cmswire.com/contact-center/klarna-ceo-were-giving-ai-more-customer-service-work-not-less/)

### Inferences
- Regulated finance does run agents (A2 holds), but the regulator-reported pattern — decision support, human approval, logged actions, ≤9% expecting consequential actions — is the opposite of "no predefined workflows". Anything sold here would have to present cooperation as *recommendation plus audit trail*, not autonomous agent-to-agent action.
- Every named deployment is on a platform the bank built or co-built with a model provider (Eliza, Stylus/Arc, Goldman with embedded Anthropic engineers). I found no tier-1 bank buying a third-party cooperation layer; that absence is not proof, since I could not search for it specifically.
- Allianz Nemo and the Forrester remark on Goldman suggest the first agent wins are in tasks whose outputs are deterministically checkable — a predefined multi-agent pipeline handles them.
- The KYC/onboarding loss is the kind of cross-function hand-off problem Rulo's thesis points at, but the only number is from a vendor that sells the fix.

### Gaps
- Not searched (budget exhausted): claims leakage and cycle-time data; post-trade breaks/reconciliation cost (DTCC, ESMA settlement-fail data); "three lines" duplication; regulatory-change volume and cost; DORA and EU AI Act obligations; EIOPA's AI survey of insurers; GAO's 2025 report on AI in financial services; Morgan Stanley; Evident AI Index.
- BoE 2026 sample size, respondent mix and the base for the 80/46/22/2% split were not retrieved.
- No JPMorgan primary disclosure (shareholder letter, investor day) was retrieved; a "~US$2bn annual AI savings" figure appeared only on a crypto-news aggregator and is excluded.
- A Fenergo 2024 figure of ~US$2,250 per corporate-bank KYC review appeared in a search summary without a pinned source page; excluded.

## 2. Professional services: coordination across matters, leakage, AI spend, firms running many agents

### Takeaway
Money is clearly moving into legal AI (Harvey's reported ARR, record law-firm technology spend), and one consulting firm claims tens of thousands of internal agents, but I found no measured evidence that coordination *between* agents or across matters is the problem firms are paying to solve; the spend is on per-seat vertical assistants. Evidence for this setting is partial.

### Cited Findings
- Harvey: crossed US$100M ARR in August 2025; Sacra estimates ~US$195M at end-2025 and ~US$300M in May 2026; US$160M Series F at US$8bn (Dec 2025) and a US$200M round at US$11bn (March 2026, GIC and Sequoia); Sacra reports 142,000+ lawyers across 1,500+ customers including 50% of the Am Law 100; pricing is per seat. **2026 figures are third-party estimates, not company disclosures.** [secondary] — [Sacra, Harvey at $195M ARR](https://sacra.com/research/harvey-at-195m-arr/); [Sacra company page](https://www.sacra.com/c/harvey)
- Scepticism recorded by Bloomberg Law (2025): critics say Harvey's technology is "mostly legal packaging for large language models that provides little long-term advantage." [secondary] — [Bloomberg Law](https://news.bloomberglaw.com/before-the-bar/harveys-8-billion-question-can-ai-startup-match-its-hype)
- Thomson Reuters Institute / Georgetown Law, 2026 Report on the State of the US Legal Market (January 2026): law-firm technology spending rose 9.7% in 2025, described as the fastest real growth recorded; knowledge-management spending rose 10.5%; billable-hours demand grew 2.5%; associate realisation averaged 85.6%, i.e. their work "is already being written off at significant rates". [secondary via LawNext and TR pages; the report PDF was not opened] — [LawNext, Jan 2026](https://www.lawnext.com/2026/01/legal-tech-spending-surges-9-7-as-firms-race-to-integrate-ai-says-report-on-state-of-legal-market/); original: [TR 2026 State of the US Legal Market PDF](https://www.thomsonreuters.com/en-us/posts/wp-content/uploads/sites/20/2026/01/2026-State-of-the-US-Legal-Market.pdf)
- McKinsey: CEO Bob Sternfels said (CES and HBR IdeaCast, January 2026) the firm has about 40,000 human staff and 20,000–25,000 AI agents (reports differ), aims for parity, and that agents saved 1.5 million work hours over the past year on research and synthesis. [secondary — no McKinsey primary document retrieved; counts inconsistent across outlets] — [Business Insider via AOL](https://www.aol.com/articles/ceo-bob-sternfels-says-mckinsey-104101693.html); 20,000 figure in [OfficeChai](https://officechai.com/ai/mckinsey-now-has-60000-people-but-20000-of-them-are-ai-agents-mckinseys-bob-sternfels)

### Inferences
- A 10.5% rise in knowledge-management spend and associate write-offs are consistent with a cross-matter knowledge-reuse problem, but neither figure measures coordination failure directly.
- McKinsey's "personalised agents" claim supports A1/A2 as stated by the firm, yet it is a self-reported count with no definition of "agent" and the agents run on McKinsey's own platform.
- Per-seat pricing at Harvey means the buyer is paying for individual lawyer productivity. Whether firms then need cross-agent coordination is untested in what I found.

### Gaps
- Not searched (budget exhausted): Legora; Thomson Reuters CoCounsel adoption and revenue; Deloitte Zora, EY.ai, PwC agent OS, KPMG Workbench; conflict-check cost and delay; staffing/resource allocation; Clio Legal Trends utilisation/realisation data; accounting-firm adoption; agencies; billable-hour pricing change; court sanctions for AI errors.
- A Thomson Reuters Institute report on agentic AI in legal ("...unique oversight challenges") appeared by title only in search results; contents and URL not confirmed.
- No evidence found either way on firms needing coordination across many agents.
- No documented lawyer↔counterparty agent interaction found (not searched).

## 3. Public sector, defence/emergency response and large non-profits

### Takeaway
The only public-sector evidence I retrieved is GAO's long-running measurement of fragmentation, overlap and duplication, which is very large (about US$774bn in cumulative financial benefits from acting on it) — but those savings came from congressional and agency action on audit recommendations, not from tooling. Everything else in this setting is a gap.

### Cited Findings
- GAO 2025 annual report on fragmentation, overlap and duplication (GAO-25-107604, 13 May 2025, 15th in the series): GAO's work since 2011 has produced about US$725bn in financial benefits, up roughly US$57bn on the 2024 report; 142 matters for Congress and 1,907 recommendations for agencies since 2011; title cites potential for "an Additional One Hundred Billion Dollars or More in Future Financial Benefits". [publisher excerpt] — [GAO-25-107604](https://www.gao.gov/products/gao-25-107604); [GAO press release](https://www.gao.gov/press-release/gao-recommendations-have-led-725-billion-financial-benefits-new-duplication-and-cost-savings-report-shows-potential-another-100-billion-or-more)
- GAO 2026 annual report (GAO-26-108505, May 2026): about US$774.3bn in cumulative financial benefits, up about US$49.3bn. [publisher excerpt] — [GAO-26-108505](https://www.gao.gov/products/gao-26-108505)

### Inferences
- Inter-agency fragmentation is the best-measured coordination problem in any of the four settings, and it is tracked by an independent auditor. It does not follow that software fixes it: the remedy GAO measures is statutory and managerial change.

### Gaps
- Not searched (budget exhausted) — this whole setting beyond GAO duplication: UK NAO and PAC reports; disaster after-action reports and interoperability failures; social-services case-management silos; FedRAMP and sovereignty constraints; procurement lead times and sales-cycle length; GSA USAi; UK Humphrey; state DMV and DoD deployments; GAO's federal AI use-case inventory work; non-profit and grant-compliance evidence.
- No evidence retrieved on whether public bodies operate agents at all.

## 4. SMBs (5–250 employees): coordination or capacity? adoption, spend, "AI employee" market

### Takeaway
An "AI employee" for local businesses is a demonstrated market at one vendor (Podium reports US$150M of AI-agent ARR), but the product replaces front-office capacity (answering, booking, lead conversion) rather than coordinating people; independent survey data put small-firm AI use far below vendor-adjacent surveys and show it rising with firm size.

### Cited Findings
- Podium: CEO Eric Rea announced on 22 Oct 2026 that AI-agent ARR passed US$150M, two and a half years after launch; more than 20,000 agents deployed, about double the ~10,000 reported in January 2026 at US$100M AI ARR; target industries are automotive dealerships, home services, aesthetics and healthcare. The figure is AI-specific; total company ARR is not public. Company claim, unaudited. [secondary — original is the CEO's X post / Podium release] — [American Med Spa Association](https://www.americanmedspa.org/news/podium-reports-150-million-in-ai-agent-annual-recurring-revenue/); [Pulse 2.0](https://pulse2.com/podium-surpasses-150-million-in-ai-agent-annual-recurring-revenue-and-deploys-more-than-20000-ai-agents/); [ARR Club](https://www.arr.club/research/how-podium-built-150m-arr-twice)
- NFIB 2025 Small Business and Technology Survey (random sample drawn from 20,000 NFIB member owners; fielded 6–31 March 2025; responses received not retrieved): "Twenty-four percent of small business owners currently use AI tools like ChatGPT, Grammarly, Canva, etc."; 21% at firms with single-digit employees versus nearly half at firms with 50 or more; 98% of AI users reported no change in employee numbers; top planned uses were communications (29%) and marketing (27%). [publisher excerpt] — [NFIB](https://www.nfib.com/news/analysis/nfib-survey-sheds-light-on-new-technologies-for-small-business/)
- Goldman Sachs 10,000 Small Businesses Voices survey (January–February 2026): 76% say they currently use AI; "Ninety-three percent report positive business impact, yet only 14% have fully integrated AI into core operations." Respondents are programme alumni, not a random sample of small firms. [publisher excerpt] — [Goldman Sachs press release, 2026](https://www.goldmansachs.com/pressroom/press-releases/2026/small-businesses-embrace-ai-but-need-training-and-support-to-fully-harness-it)

### Inferences
- The 24% (NFIB, 2025) versus 76% (Goldman alumni, 2026) spread is mostly sample and definition, with a year between them; neither shows agent use.
- NFIB's size gradient (21% → ~50%) suggests the upper end of the 5–250 band is where AI is actually present. Whether coordination problems appear at that size is not something I found evidence on.
- Podium's revenue shows SMBs pay for an agent that does a job no one is available to do. That is a capacity sale through a vertical vendor, not a cooperation sale.

### Gaps
- Located but not read (leads only, no figures taken): [US Chamber, Empowering Small Business 2026 PDF](https://www.uschamber.com/assets/documents/Empowering-Small-Business-The-Impact-of-Technology-on-U.S.-Small-Business-Small-Business-Report-2026.pdf); [JPMorganChase Institute, Understanding AI use by small businesses](https://www.jpmorganchase.com/institute/all-topics/business-growth-and-entrepreneurship/understanding-ai-use-by-small-businesses) (likely payments-based evidence of paid AI use); [FRBSF brief on AI adoption in the 2024 Small Business Credit Survey, July 2026](https://www.frbsf.org/research-and-insights/publications/community-development-research-briefs/2026/07/ai-adoption-in-small-businesses-2024-sbcs/); [Intuit 2026 AI Impact Report](https://www.intuit.com/blog/global-stories/ai-impact-report/).
- Not searched (budget exhausted): Census BTOS; Salesforce SMB Trends; OECD; Xero; Thryv; Ramp AI Index; price points and churn for team seats, AI receptionists and bookkeeping agents; Sintra, Marblism, Housecall Pro, ServiceTitan, Toast, GoDaddy Airo, Wix, Shopify Sidekick.
- **The central question — do firms under ~50 staff have coordination problems or only capacity problems — is unanswered by direct evidence.**

## 5. Emergent cooperation versus predefined workflows; agent-to-agent interaction across organisational boundaries

### Takeaway
The only cross-boundary evidence I found cuts against the thesis: large US banks are blocking customers' outside agents from acting in accounts. Inside firms, the documented multi-agent systems are fixed pipelines with a human decision at the end.

### Cited Findings
- Reporting from October 2026 (attributed in part to Reuters; whether the executives' remarks were made on an earnings call was not confirmed): major US banks restrict third-party AI agents that log in with customers' credentials; JPMorgan CFO Jeremy Barnum said the bank considers credential sharing insecure and blocks such services where it can, and that customers who hand over credentials bear responsibility; Jamie Dimon is quoted: "You don't want rogue agents, and there could be thousands of them." JPMorgan allows view-only retrieval through intermediaries such as Plaid, not money movement; Morgan Stanley reportedly blocks as a precaution; a person familiar told Reuters JPMorgan had seen no rogue-agent incidents. [secondary — exact wording not checked against the transcript] — [AI News](https://www.artificialintelligence-news.com/news/banks-block-ai-agents-open-banking-rule/); [Moneylife](https://www.moneylife.in/article/us-banks-block-outside-ai-agents-over-fears-they-could-access-accounts-and-move-money-without-clear-authorisation-reports/82014.html)
- Allianz Nemo: seven agents in a fixed sequence, human final decision (see section 1). — [Allianz, 3 Nov 2025](https://allianz.com/en/mediacenter/news/articles/251103-when-the-storm-clears-so-should-the-claim-queue.html)
- BoE/FCA 2026: no more than 9% of respondents expect agents to approve customer outcomes, trade, pay or change limits within 12 months (see section 1). — [Bank of England 2026 survey](https://www.bankofengland.co.uk/report/2026/artificial-intelligence-in-uk-financial-services-2026)

### Inferences
- For A3 (agents across providers and organisations), finance currently shows the incumbent on the receiving side refusing the interaction unless it runs over its own API on its own terms.
- I found no case in any of the four settings where parties with separate intentions cooperated through agents without a predefined process. Given how few searches ran, treat this as "not found", not "does not exist".

### Gaps
- Not searched (budget exhausted): insurer↔claimant agents (including AI appeal tools against AI denials); buyer↔seller negotiation agents; lawyer↔counterparty; A2A/MCP adoption in these sectors; agentic-commerce programmes.

## 6. Buying behaviour and willingness to pay

### Takeaway
What I could source points to large regulated firms building in-house on model providers and to law firms buying per-seat vertical tools; contract values, sales cycles, data-residency hurdles and open-source appetite are unsourced gaps.

### Cited Findings
- Tier-1 banks run agents on platforms they built: BNY's Eliza, Citi's Stylus Workspaces and Arc, Goldman with embedded Anthropic engineers (sources in section 1). — [Citi Perspectives, 2026](https://www.citigroup.com/global/news/perspectives/2026/competitive-differentiator-david-griffiths-building-worlds-most-ai-empowered-financial-institution); [American Banker](https://www.americanbanker.com/news/goldman-equips-ai-agents-do-trade-accounting-onboarding)
- UK-regulated firms report vendor due diligence, human approval and pre-deployment review at rates above 90%. [publisher excerpt] — [Bank of England 2026 survey](https://www.bankofengland.co.uk/report/2026/artificial-intelligence-in-uk-financial-services-2026)
- Law firms: technology spend +9.7% in 2025; Harvey sells per seat. — [LawNext](https://www.lawnext.com/2026/01/legal-tech-spending-surges-9-7-as-firms-race-to-integrate-ai-says-report-on-state-of-legal-market/); [Sacra](https://www.sacra.com/c/harvey)
- KYC/AML operations budgets average US$72.9m per firm in a vendor survey. — [Fenergo](https://www.fenergo.com/newsroom/global-financial-institutions-struggle-with-rising-client-losses-and-compliance-costs-as-ai-adoption-increases-fenergo)
- SMBs pay a vertical vendor for agents: Podium's US$150M AI ARR across 20,000+ agents (company claim). — [American Med Spa Association](https://www.americanmedspa.org/news/podium-reports-150-million-in-ai-agent-annual-recurring-revenue/)

### Inferences
- Dividing Podium's reported ARR by its reported agent count implies roughly US$7,500 per agent per year. This is my arithmetic on two company claims, not a published price.
- A new vendor selling to banks would face the >90% vendor-due-diligence gate before any pilot.

### Gaps
- Who signs, contract values, sales-cycle length, data-residency and FedRAMP hurdles, incumbent-suite preference (Microsoft, Salesforce, ServiceNow) and open-source/self-hosted appetite: none sourced — not searched.

## 7. New capabilities previously infeasible (continuous cross-silo monitoring and liaison roles)

### Takeaway
I found no measured outcome for an always-on cross-silo monitoring or liaison agent in any of the four settings; the nearest evidence is banks staffing narrowly scoped "digital employees".

### Cited Findings
- BNY's digital employees do bounded standing jobs such as payment validation and code remediation, each with its own login and a human manager. [secondary] — [Axios, 17 Oct 2025](https://www.axios.com/2025/10/17/ai-wall-street-digital-workers)
- Goldman's CIO floated future agents for employee surveillance and pitchbook preparation — a stated possibility, not a deployment. [secondary] — [American Banker](https://www.americanbanker.com/news/goldman-equips-ai-agents-do-trade-accounting-onboarding)
- Despite 82% reporting advanced AI in KYC/AML, automation of periodic KYC reviews averages about a third (vendor survey). — [Fenergo](https://www.fenergo.com/newsroom/global-financial-institutions-struggle-with-rising-client-losses-and-compliance-costs-as-ai-adoption-increases-fenergo)

### Inferences
- Persistent agents with an identity and an owner are being adopted in at least one bank, which matches Rulo's shape of "loop with a responsible human". The jobs given to them are narrow and predefined.

### Gaps
- Regulatory-change-against-policy monitoring, grant-condition tracking and cross-matter knowledge matching: no deployments or outcomes found — not searched.

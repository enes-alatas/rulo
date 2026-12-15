# Agent interoperability standards, registries and cross-provider ecosystems (as of 2026-12-15)

Reading key. Every source was accessed on 2026-12-15.
- **[P]** = I opened and read the cited page itself this session.
- **[S]** = I only reached a search-result snippet or secondary coverage. The original host was blocked by this session's network allowlist (linuxfoundation.org, aaif.io, a16z.com, axios.com, techcommunity.microsoft.com, learn.microsoft.com, databricks.com, genai.owasp.org, github.com API and others), or returned HTTP 403 (gartner.com, thenewstack.io) or a paywall redirect (theregister.com). Treat every [S] figure as unverified against its original.
- The shared web-search budget ran out part-way through. Several named items in the brief therefore have no evidence at all; they are listed under Gaps, not filled in.

## 1. Status, governance, version and real adoption of each protocol

### Takeaway
The plumbing layer is commoditised and consolidating under one roof: MCP (tools/data) has measured, very large usage, and A2A (agent-to-agent task delegation) has broad declared support but little measured traffic. What the protocols standardise is transport, schema, auth and task lifecycle; an 18-protocol academic survey finds almost none standardise clarification, shared context or verification, and none of the sources I read describes conflict detection or proactive coordination.

### Cited Findings

**Model Context Protocol (MCP)**
- [P] Governance: donated by Anthropic to the Agentic AI Foundation (AAIF, a Linux Foundation directed fund) on 2025-12-09. "The governance model we introduced earlier this year continues as is"; the Linux Foundation "will not dictate the technical direction of MCP." — [MCP blog, 2025-12-09](https://blog.modelcontextprotocol.io/posts/2025-12-09-mcp-joins-agentic-ai-foundation/)
- [P] Adoption at donation (Dec 2025): "Over 97 million monthly SDK downloads, 10,000 active servers", with "first-class client support across major AI platforms like ChatGPT, Claude, Cursor, Gemini, Microsoft Copilot, Visual Studio Code". Project self-report. — [MCP blog, 2025-12-09](https://blog.modelcontextprotocol.io/posts/2025-12-09-mcp-joins-agentic-ai-foundation/)
- [P] Current version: spec `2026-07-28`, released 2026-07-28. It moves MCP "from a bidirectional stateful protocol into a request/response stateless protocol"; retires the initialize handshake and session header; adds header-based routing so gateways can route and meter; deprecates Dynamic Client Registration "in favor of CIMD"; moves Tasks to an extension; formalises extensions including Enterprise Managed Authorization. Roots, Sampling and Logging are deprecated. — [MCP blog, 2026-07-28](https://blog.modelcontextprotocol.io/posts/2026-07-28/)
- [P] Adoption mid-2026: Tier 1 SDKs see "close to half-a-billion downloads a month"; the TypeScript and Python SDKs have each passed 1 billion total downloads. Project self-report; SDK downloads include CI and transitive installs, so they overstate distinct deployments. — [MCP blog, 2026-07-28](https://blog.modelcontextprotocol.io/posts/2026-07-28/)
- [P] VentureBeat (2026-07-28) reports about 250 million SDK downloads per week, and that Anthropic's share of contributions has fallen below half by the AAIF executive director's estimate. Lead maintainer David Soria Parra: "I do have veto rights, technically." Some companies are slowed by "MCP's authorization gap"; proof-of-possession and workload identity federation are proposals only. — [VentureBeat, 2026-07-28](https://venturebeat.com/ai/mcp-just-got-its-biggest-update-ever-heres-what-changes-for-ai-agents/)
- [P] Independent count of the server population: the MCPZoo dataset holds "64,611 unique MCP servers (113,927 in total)". — [arXiv 2607.11086, 2026-07-13](https://arxiv.org/abs/2607.11086). A separate scan found "over 21,000 server instances detectable on the public internet", 640 confirmed production servers, and "41.6% of confirmed servers disappear within three days". — [arXiv 2608.00150, 2026-07-31](https://arxiv.org/abs/2608.00150)
- [S] The official MCP registry reportedly listed 9,652 servers on 2026-05-24; another estimate gives about 15,930 public servers across four registries. Third-party blogs; not verified. — [dev.to summary](https://dev.to/gentic_news/mcp-hits-10k-servers-97m-monthly-sdk-downloads-by-may-2026-1jbk)
- [P] What MCP does not cover: it "does not define protocol-level mechanisms for clarification, shared context maintenance, or intent verification." — [arXiv 2604.02369, Mar–Apr 2026](https://arxiv.org/html/2604.02369v1). The 2026-07-28 release post mentions no registry and no agent-to-agent features. — [MCP blog, 2026-07-28](https://blog.modelcontextprotocol.io/posts/2026-07-28/)

**Agentic AI Foundation (AAIF)**
- [P] Launched 2025-12-09 with MCP (Anthropic), AGENTS.md (OpenAI) and goose (Block). Platinum members besides the three contributors: AWS, Microsoft, Bloomberg, Cloudflare, Google. — [InfoQ, 2025-12-23](https://www.infoq.com/news/2025/12/agentic-ai-foundation/)
- [P] Membership grew "from about 40 members at its December inauguration to 240" by July 2026; members include CERN and Consumer Reports. Figure given by AAIF's executive director to VentureBeat. — [VentureBeat, 2026-07-28](https://venturebeat.com/ai/mcp-just-got-its-biggest-update-ever-heres-what-changes-for-ai-agents/)
- [S] AAIF said it was "146 members strong" on 2026-02-24. — [AAIF blog](https://aaif.io/blog/aaifs-first-quarter-success-story-new-members-technical-wins-and-open-governance). A wiki reports 247 organisations in August 2026 and agentgateway as a fourth hosted project on 2026-06-04. — [Latent Space wiki](https://latent.space/wiki/aaif/)
- [P] Criticism at launch: a Hacker News commenter quoted by InfoQ said "It feels far too early for a protocol that's barely a year old with so much turbulence to be donated." — [InfoQ, 2025-12-23](https://www.infoq.com/news/2025/12/agentic-ai-foundation/)

**Agent2Agent (A2A)**
- [S] Google donated A2A to the Linux Foundation in June 2025. — [Linux Foundation press release](https://linuxfoundation.org/press/linux-foundation-launches-the-agent2agent-protocol-project-to-enable-secure-intelligent-communication-between-ai-agents)
- [S] On 2026-04-09 the Linux Foundation said A2A had passed 150 supporting organisations, landed in major cloud platforms, released "version 1.0, its first stable specification" and seen "enterprise production use". Project self-report; I could not open it to check named deployments or volumes. — [Linux Foundation press release](https://www.linuxfoundation.org/press/a2a-protocol-surpasses-150-organizations-lands-in-major-cloud-platforms-and-sees-enterprise-production-use-in-first-year)
- [S] Axios reported on 2026-08-17 that A2A "gets a new home" as a hosted project of AAIF. Single source, headline only; unconfirmed. — [Axios, 2026-08-17](https://axios.com/2026/08/17/a2a-agentic-ai-foundation-open-ai-standards)
- [P] Coverage: discovery through Agent Cards at `agent-card.json`; identity through OAuth 2.0 bearer tokens or mutual TLS; clarification queries when a request is ambiguous; context tracked through task IDs and lifecycle states. A2A is one of only three protocols (with Agora and PXP) that "provide relatively explicit support" for clarification, context and verification. — [arXiv 2604.02369](https://arxiv.org/html/2604.02369v1)
- [P] "A2A enables peer-to-peer task delegation using capability-based Agent Cards." — [arXiv 2505.02279, May 2025](https://arxiv.org/abs/2505.02279)

**Agent Communication Protocol (ACP, IBM/BeeAI)**
- [S] IBM Research and Google announced that ACP "is officially merging with A2A under the Linux Foundation umbrella"; the ACP team is winding down development and BeeAI now uses A2A. Exact date not verified (2025). — [LF AI & Data](https://lfaidata.foundation/?p=7689)

**AGNTCY (Cisco → Linux Foundation), OASF, SLIM**
- [S] Moved to the Linux Foundation in July 2025 with Cisco, Dell Technologies, Google Cloud, Oracle and Red Hat as formative members. — [Linux Foundation press release](https://www.linuxfoundation.org/press/linux-foundation-welcomes-the-agntcy-project-to-standardize-open-multi-agent-system-infrastructure-and-break-down-ai-agent-silos)
- [S] Cisco's Outshift says the ecosystem has "nearly 150 members" and six working groups in 2026. Vendor figure. The only named deployment the search surfaced was SoftServe on SLIM. — [Outshift](https://outshift.cisco.com/the-internet-of-agents/agntcy)
- [P] Coverage: ACP-AGNTCY uses registry services for discovery, OASF descriptors for capability description, Threads for shared context, and supports nested agent-to-agent calls. — [arXiv 2604.02369](https://arxiv.org/html/2604.02369v1)

**Agent Network Protocol (ANP)**
- [P] Discovery through `.well-known/agent-descriptions`; identity through DIDs (`did:wba`) with signed requests. The survey describes no negotiation or context-sharing mechanism. — [arXiv 2604.02369](https://arxiv.org/html/2604.02369v1)
- [P] "ANP supports open network agent discovery and secure collaboration using W3C decentralized identifiers." — [arXiv 2505.02279](https://arxiv.org/abs/2505.02279)

**Agent payments: OpenAI Agentic Commerce Protocol, Google AP2/UCP, Visa TAP**
- [P] OpenAI launched Instant Checkout and the Agentic Commerce Protocol on 2025-09-29, co-developed with Stripe: "an open standard for AI commerce that lets AI agents, people, and businesses work together to complete purchases." Live for US Etsy sellers; over a million Shopify merchants "coming soon"; single-item purchases only at launch; merchants pay a fee on completed purchases. No governing body named. — [OpenAI, 2025-09-29](https://openai.com/index/buy-it-in-chatgpt/)
- [S] Google launched AP2 in September 2025 with more than 60 merchants and financial institutions. — [TechCrunch, 2025-09-16](https://techcrunch.com/2025/09/16/google-launches-new-protocol-for-agent-driven-purchases/)
- [P] On 2026-05-19, eight months later, AP2 was still not live in Google's own products: Google said it would bring it "in the coming months". Google's Universal Commerce Protocol powers Universal Cart, rolling out in the US from that date. The article gives no merchant or transaction counts. — [TechCrunch, 2026-05-19](https://techcrunch.com/2026/05/19/googles-new-universal-cart-wants-to-follow-your-entire-shopping-journey-across-the-internet/)
- [P] Three competing standards (AP2, ACP, Visa TAP) launched within weeks. "The better the protocol proposals get, the more likely they are to end up being walled gardens and very hard to interoperate." (Louis Amira, Circuit and Chisel). No adoption numbers. — [VentureBeat, 2025-10-15](https://venturebeat.com/ai/google-vs-openai-vs-visa-competing-agent-protocols-threaten-the-future-of-ai)
- [P] AWS and Visa published multi-agent commerce blueprints with Expedia Group, Intuit and Eurostars Hotel: "Developers need to design coordination patterns for these complex, multi-agent workflows." (Scott Mullins, AWS). — [VentureBeat, 2025-11-30](https://venturebeat.com/ai/agent-coordination-is-the-missing-piece-in-ai-commerce-new-aws-and-visa)

**Cross-protocol comparisons**
- [P] A survey of 18 protocols (MCP, agents.json, Agent Protocol, ACP-AGNTCY, ACP-IBM, ACP-AgentUnion, ACN, A2A, Agora, LOKA, ANP, Coral, AITP, LMOS, CrowdES, SPPs, PXP, WAP) rates them on transport, streaming, security, schema, lifecycle, error, clarify, context and verify. "Semantic support remains sparse and uneven"; "many protocols help agents exchange messages correctly without ensuring they understand them in the same way." Semantic work is "often pushed into prompts, wrappers, or application-specific orchestration logic." arXiv preprint, not confirmed peer-reviewed. — [arXiv 2604.02369, 2026-03-30, rev. 2026-04-13](https://arxiv.org/html/2604.02369v1)
- [P] The same paper on fragmentation: ecosystems "risk becoming 'vertically integrated stacks' that do not interoperate fluidly"; "each additional protocol supported multiplies the integration surface area"; "choices made now may lead to lock-in or stranded systems." — [arXiv 2604.02369](https://arxiv.org/html/2604.02369v1)
- [P] A critical analysis of combining A2A and MCP says integration creates "unique, emergent challenges at their intersection" and calls for "robust semantic negotiation mechanisms." — [arXiv 2505.03864, 2025-05-06](https://arxiv.org/abs/2505.03864)

### Inferences
- INFERENCE: Discovery, capability description, auth and task delegation are free and converging on MCP plus A2A under Linux Foundation governance. A product whose value is "agents can find and call each other" has no defensible ground.
- INFERENCE: The documented protocol gap is semantic (shared understanding, context, verification), not transport. That is adjacent to Rulo's "shared context" claim, but the academic framing is about two agents understanding one request, not about organisation-level cooperation.
- INFERENCE: MCP's measured usage is mostly agent-to-tool. A2A's evidence is declared support. The two should not be read as equally adopted.
- INFERENCE: Agent payments show the pattern to expect elsewhere: each platform owner ships its own "open" protocol, and announced partner counts run far ahead of live product.

### Gaps
- No evidence gathered (search budget exhausted before these queries ran): NANDA (MIT), AG-UI, Agent Client Protocol (Zed), W3C AI Agent Protocol Community Group, IETF agent drafts, Mastercard Agent Pay, AGENTS.md adoption counts, goose adoption. InfoQ mentions an "Agent Client Protocol (ACP) Registry" in passing, which is the only data point. — [InfoQ, 2026-04-17](https://www.infoq.com/news/2026/04/aws-agent-registry-preview)
- GitHub stars, releases and contributor counts for every repository: the session's GitHub access returned 403 for all of them.
- A2A SDK download figures, the list of 150 organisations, and named production users: in the Linux Foundation release I could not open.
- Visa TAP merchant counts: Visa's executive declined to give targets, per the search summary of VentureBeat; I did not open that article.

## 2. Evidence of real multi-vendor, cross-organisation agent-to-agent traffic in production

### Takeaway
I found no measured volume of cross-organisation agent-to-agent traffic anywhere. The evidence is declared support, single-company practitioner accounts and survey self-reports of multi-agent orchestration inside one enterprise; the one survey that measured it shows 73% of enterprises on a single orchestration platform.

### Cited Findings
- [P] KPMG Q2 2026 Pulse (204 US leaders at $1B+ revenue companies, fielded 2026-04-28 to 05-25): the share "orchestrating multiple agents across workflows" rose from 9% to 18% quarter over quarter; agent deployment was 53% versus 55% the prior quarter. The release does not address cross-vendor interoperability. — [KPMG, 2026-06-24](https://kpmg.com/us/en/media/news/q2-ai-pulse-2026.html)
- [P] VB Pulse, September 2026 (107 enterprises using a listed orchestration platform; self-selected VentureBeat readers and a panel): "Of enterprises running agent orchestration, 73% use a single platform"; 20% use two; 7% three or more. 63% plan a new, additional or replacement platform within 12 months. The report does not mention MCP or A2A. — [VentureBeat, Sept 2026](https://venturebeat.com/vb-pulse-agentic-orchestration-report-september-2026)
- [P] Cisco survey cited by VentureBeat: 85% of surveyed enterprise customers have pilot agent programmes but only 5% have reached production. Original Cisco survey not opened. — [VentureBeat, 2026-03-30](https://venturebeat.com/security/rsac-2026-agent-identity-frameworks-three-gaps)
- [P] AWS Agent Registry named customers at preview: Southwest Airlines and Zuora; "Zuora deploys 50 agents." These are intra-company inventories, not cross-organisation traffic. — [InfoQ, 2026-04-17](https://www.infoq.com/news/2026/04/aws-agent-registry-preview)
- [P] Microsoft's Judson Althoff: "Tens of millions of agents appeared in the Agent 365 Registry" within two months of preview. Vendor claim; counts registered agents inside tenants, not agent-to-agent calls. — [VentureBeat, 2026-03-09](https://venturebeat.com/technology/microsoft-says-ungoverned-ai-agents-could-become-corporate-double-agents-its)
- [S] A practitioner account on the AAIF blog of a production multi-agent assistant concludes "We'd choose A2A again", but says the SDK alone was not enough and a wrapper of about four hundred lines was needed. — [AAIF blog](https://aaif.io/blog/what-we-learned-putting-a2a-into-production)
- [S] A 2026 practitioner analysis: "'Supported by' is not the same thing as 'deeply used in production by most developers'." — [glukhov.org](https://glukhov.org/ai-systems/comparisons/a2a-protocol-2026-adoption/)
- [P] Honeycomb, quoted in the MCP release post: "nearly 20% of all monthly interactive queries are now made by agents!" This is agent-to-tool traffic in one product. — [MCP blog, 2026-07-28](https://blog.modelcontextprotocol.io/posts/2026-07-28/)

### Inferences
- INFERENCE: Cross-vendor, cross-organisation A2A is still mostly announcement. The measurable traffic is agents calling tools (MCP) inside one organisation's boundary.
- INFERENCE: If 73% of enterprises run one orchestration platform, the near-term buyer problem is "many agents on one platform plus humans", which the platform owner is best placed to solve. A cross-harness cooperation layer addresses the 27%.
- INFERENCE: The 63% planning another platform within a year could widen the multi-platform share, but that is a stated plan in a small self-selected sample.

### Gaps
- No named case study with volumes of agents from two different organisations transacting over A2A. The Linux Foundation release may name some; I could not read it.
- The VB Pulse waves disagree sharply (Microsoft 38.6% as primary platform in February; 8% in September), which points to small, unstable samples. See question 5.

## 3. Agent identity and registries: who already claims one view of all agents across vendors

### Takeaway
The "one inventory of every agent across vendors" claim is already made by Microsoft (Agent 365, generally available, $15 per user per month), AWS (Agent Registry) and SAP (AI Agent Hub), with Google offering a cloud-scoped registry. Depth of control outside each vendor's own platform is admitted to vary, and there is no cross-vendor agent identity standard.

### Cited Findings
- [P] Microsoft Agent 365 reached general availability around 2026-05-01. Price: "$15 per user per month", also inside the $99 Microsoft 365 E7 suite; priced per person who manages, sponsors or uses agents, not per agent. — [VentureBeat, 2026-05-04](https://venturebeat.com/technology/microsoft-takes-agent-365-out-of-preview-as-shadow-ai-becomes-an-enterprise-threat); [VentureBeat, 2026-03-09](https://venturebeat.com/technology/microsoft-says-ungoverned-ai-agents-could-become-corporate-double-agents-its)
- [P] Agent 365 scope: a single view of agents built in Copilot Studio, deployed on AWS Bedrock, running as SaaS integrations or installed locally on Windows. Registry sync (preview in May 2026) connects to AWS Bedrock and Google Cloud and can start, stop or delete agents. Depth of controls varies by cloud provider, per Microsoft's David Weston. For LangChain and CrewAI there is an SDK "with varying levels of integration." — [VentureBeat, 2026-05-04](https://venturebeat.com/technology/microsoft-takes-agent-365-out-of-preview-as-shadow-ai-becomes-an-enterprise-threat); [VentureBeat, 2026-03-09](https://venturebeat.com/technology/microsoft-says-ungoverned-ai-agents-could-become-corporate-double-agents-its)
- [S] Microsoft's July 2026 update says registry sync is generally available and inventories agents that run outside Microsoft platforms; Entra Agent ID is the identity anchor. — [Microsoft Tech Community, July 2026](https://techcommunity.microsoft.com/blog/agent-365-blog/whats-new-in-agent-365-%E2%80%93-july-2026/4543654); [Microsoft Learn](https://learn.microsoft.com/en-us/entra/agent-id/agent-registry-convergence)
- [P] AWS Agent Registry (Bedrock AgentCore), public preview April 2026: "The registry indexes agents regardless of where they run", with "native support for both MCP and A2A protocols" and "a hybrid search that blends keyword and semantic matching." Records become discoverable only after approval. Roadmap includes cross-registry federation. A hands-on tester found natural-language filter constraints "significantly reduced precision". — [InfoQ, 2026-04-17](https://www.infoq.com/news/2026/04/aws-agent-registry-preview)
- [P] InfoQ (2026-12-12): AWS and Google Cloud registries "catalog agents, MCP servers, tools, and skills as governed resources inside each cloud's own IAM and lifecycle model"; "These registries suit organizations whose agents already run on one cloud." — [InfoQ, 2026-12-12](https://www.infoq.com/news/2026/12/cloudsmith-ai-skill-registry/)
- [S] SAP launched AI Agent Hub at Sapphire 2026 as a vendor-agnostic inventory that auto-discovers agents, LLMs and MCP servers across vendors. Article returned 403; snippet only. — [The New Stack](https://thenewstack.io/sap-ai-agent-hub/)
- [P] RSAC 2026 review of Cisco, CrowdStrike, Microsoft and Palo Alto Networks agent identity frameworks: "No cross-vendor identity standard exists." "Agent-to-agent delegation needs a trust primitive that does not exist in OAuth, SAML, or MCP." Three open gaps: agents modifying their own governing rules, unverified agent-to-agent delegation, and abandoned agents keeping live credentials. — [VentureBeat, 2026-03-30](https://venturebeat.com/security/rsac-2026-agent-identity-frameworks-three-gaps)
- [P] Okta co-developed MCP's Enterprise Managed Authorization extension. — [VentureBeat, 2026-07-28](https://venturebeat.com/ai/mcp-just-got-its-biggest-update-ever-heres-what-changes-for-ai-agents/)
- [P] Microsoft Cyber Pulse (February 2026), cited by VentureBeat: 29% of agents in surveyed organisations operate "without approval from IT or security teams"; more than 80% of Fortune 500 companies are "actively using AI agents built with low-code and no-code tools." Vendor research; original not opened. — [VentureBeat, 2026-03-09](https://venturebeat.com/technology/microsoft-says-ungoverned-ai-agents-could-become-corporate-double-agents-its)
- [S] Gartner (2026-04-28): by 2028 an average Fortune 500 enterprise will have over 150,000 agents, up from fewer than 15 in 2025; only 13% of organisations think they have the right agent governance. Analyst forecast; page returned 403. — [Gartner](https://www.gartner.com/en/newsroom/press-releases/2026-04-28-gartner-identifies-six-steps-to-manage-artificial-intelligence-agent-sprawl)
- [P] The control-plane contest: "enterprises are not willing to give full orchestration control to any single provider"; "Orchestration inside any single vendor is still a walled garden" (Goomanovsky, BAND); Microsoft: "we're providing a single control plane to observe, govern, and secure agents". — [VentureBeat, 2026-05-15](https://venturebeat.com/orchestration/claudes-next-enterprise-battle-is-not-models-its-the-agent-control-plane)

### Inferences
- INFERENCE: Cross-vendor agent inventory is being bundled into suites enterprises already pay for. A standalone registry is not an opening for Rulo.
- INFERENCE: These registries hold the raw material a proactive cooperation feature would need (who owns which agent, what it can do). The registry owner can add that feature more cheaply than an outsider can acquire the data.
- INFERENCE: The unsolved identity problem (trusted delegation between agents from different vendors) is a blocker for Rulo's externally operated agents, and it is a security-vendor problem, not a cooperation-product problem.

### Gaps
- No evidence gathered on Okta Cross App Access adoption, AWS Bedrock AgentCore Identity, Google Agentspace gallery, GoDaddy ANS, Salesforce AgentExchange, ServiceNow AI Agent Fabric / AI Control Tower, or Workday Agent System of Record. The search for these was refused when the shared budget ran out.
- A search summary said MuleSoft Agent Fabric added "Agent Scanners" in January 2026 to auto-discover agents on Bedrock, Vertex AI and Copilot Studio, and that AWS Agent Registry went generally available on 2026-08-31. Neither came with a source I could identify, so both are unverified.
- No customer counts or revenue for any registry product.

## 4. Do any protocols or registries address proactive cooperation?

### Takeaway
No protocol or registry I could read detects that two agents or teams should talk. Everything is caller-initiated: a known requester looks up a capability and invokes it. The nearest thing is a build-time duplicate check, where a human searches the registry before creating a new agent.

### Cited Findings
- [P] The 18-protocol survey's nine evaluation dimensions are transport, streaming, security, schema, lifecycle, error, clarify, context and verify. In roughly 200,000 of the paper's 206,000 characters that I had read back to me, conflict detection and proactive coordination are not discussed. The closest statement: "robust collaboration often requires proactive clarification, semantic alignment, and shared conceptual grounding." It also says protocols do not enforce or synchronise multi-agent context. — [arXiv 2604.02369](https://arxiv.org/html/2604.02369v1)
- [P] A2A's "negotiation" is clarification queries when a request is ambiguous, which is reactive. — [arXiv 2604.02369](https://arxiv.org/html/2604.02369v1)
- [P] AWS Agent Registry discovery is search by a requester (console, API or as an MCP server queried by clients such as Kiro and Claude Code). — [InfoQ, 2026-04-17](https://www.infoq.com/news/2026/04/aws-agent-registry-preview)
- [S] AWS Well-Architected agentic guidance recommends a pre-creation gate: before building a new agent a team searches the registry and must justify building another if overlapping agents exist. Snippet only. — [AWS Well-Architected Agentic AI Lens](https://docs.aws.amazon.com/wellarchitected/latest/agentic-ai-lens/agentops03-bp04.html)
- [P] KPMG respondents say agents are used to "align shared goals and success metrics across functions (64%)", "support joint decision-making (49%)" and "automate cross-functional workflows (48%)". Self-report by executives; the release does not say how. — [KPMG, 2026-06-24](https://kpmg.com/us/en/media/news/q2-ai-pulse-2026.html)
- [P] Two incidents reported at RSAC 2026 were found only by chance: "the company caught the modification by accident"; "The team discovered it after the fact." — [VentureBeat, 2026-03-30](https://venturebeat.com/security/rsac-2026-agent-identity-frameworks-three-gaps)

### Inferences
- INFERENCE: Proactive cooperation is a real white space at the protocol and registry layer. I found no evidence anyone is being paid for it, which means the white space is equally consistent with "unsolved and valuable" and "nobody is asking for it".
- INFERENCE: Duplicate-agent prevention at build time is the incumbents' current answer to "duplicate work". It is cheap, human-driven and good enough for a governance buyer. Rulo would need to show that runtime detection of duplicate work or conflicting intent catches things this misses.
- INFERENCE: Proactive detection needs read access to what agents are doing across vendor boundaries. Questions 6 and 7 show that access is getting harder, not easier.

### Gaps
- I did not find any product documentation, case study or pricing for runtime detection of conflicting agent goals or unrecognised dependencies. A search summary mentioned a vendor concept of pruning a redundant agent and subscribing it to another agent's output, with no identifiable source; unverified.
- Absence of evidence here is weak: the search budget ran out before I could query for this directly more than once.

## 5. Do enterprises actually use several model providers and several agent frameworks at once?

### Takeaway
Multi-model is well evidenced and rising. Multi-harness is not: the one survey that asked found most enterprises on a single orchestration platform, with independent frameworks losing share to model-provider and suite platforms. A3 holds at the model layer and is weak at the harness layer.

### Cited Findings
- [P] ETR survey of about 500 respondents, reported by the Wall Street Journal and summarised by SaaStr: share of enterprises using and planning to keep using each model in March 2026 was OpenAI 56% (down from 62% in September 2025), Anthropic 48% (up from 21% a year earlier), Google 40% (up from 27%), xAI 7%. The shares sum to well over 100%. Original ETR/WSJ not opened. — [SaaStr](https://www.saastr.com/whos-winning-enterprise-ai-now-claude-up-128-gemini-up-48-openai-down-8-grok-still-a-rounding-error)
- [S] Databricks AI Index: 71.1% of companies active on its gateway in the week of 2026-11-02 had used two or more model providers, up from 36% in late July; 31.4% had used four or more. Databricks' founders posted 75%. Secondary write-up; the jump in three months suggests a change in what the gateway offers as much as a change in behaviour. — [FourWeekMBA](https://fourweekmba.com/ai-71-of-firms-use-2-ai-model-providers-openai-among-adds/); original: [Databricks](https://databricks.com/blog/introducing-databricks-ai-index-state-enterprise-ai-tokenomics)
- [S] ICONIQ 2026: AI product builders use about 3.1 model providers on average, up from about 2.8 six months earlier. Builders, not enterprises at large. — [ICONIQ](https://www.iconiq.com/growth/insights/state-of-ai-bi-annual-snapshot)
- [S] Box 2026: respondents averaged 2.3 model providers in 2025; 44% say multi-model is the best way to scale AI, 23% standardise on one. Vendor survey. — [Box](https://blog.box.com/SAI26-flexible-architecture-prevents-ai-lock-in)
- [S] a16z's third CIO survey (100 Global 2000 CIOs, January 2026): 78% use OpenAI models in production; OpenAI holds about 56% wallet share. eWEEK read it as consolidation around a small group of dominant providers. — [a16z](https://a16z.com/leaders-gainers-and-unexpected-winners-in-the-enterprise-ai-arms-race/)
- [S] Okta Enterprise AI Index (June 2026): a majority of enterprise customers use more than one AI platform simultaneously. — [Okta](https://www.okta.com/newsroom/articles/the-okta-enterprise-ai-index/)
- [P] VB Pulse, September 2026 (n=107): one orchestration platform 73%, two 20%, three or more 7%. Platforms in use: OpenAI 43%, Anthropic 22%, Google 21%, Salesforce Agentforce and enterprise app platforms 15%, Microsoft 10%, Amazon Bedrock Agents 8%, LlamaIndex 7%, LangChain/LangGraph 6%. — [VentureBeat, Sept 2026](https://venturebeat.com/vb-pulse-agentic-orchestration-report-september-2026)
- [P] VB Pulse expectations for the primary control plane by end of 2027 (n=94): hybrid 34%, provider-managed 28%, external orchestration 21%, custom in-house 17%. Only 14% name vendor lock-in as the top risk of provider-held control; 28% name limited visibility. — [VentureBeat, Sept 2026](https://venturebeat.com/vb-pulse-agentic-orchestration-report-september-2026)
- [P] VB Pulse, January to February 2026 (about 70 respondents): LangChain/LangGraph as primary orchestration fell from 5.4% to 1.4% and external orchestration from 8.9% to 2.9%; "flexibility across models and tools" as a selection criterion fell from 35.7% to 25.7% while "control over agent execution" rose from 17.9% to 22.9%. — [VentureBeat, 2026-05-15](https://venturebeat.com/orchestration/claudes-next-enterprise-battle-is-not-models-its-the-agent-control-plane)
- [P] LangChain's survey (1,106 responses, 2026-11-03 to 12-07) reports security and compliance as the top production blocker at 33%, up from 16%. The page text carries no figures on number of models or frameworks used. — [LangChain](https://www.langchain.com/state-of-agent-engineering)

### Inferences
- INFERENCE: "Agents across providers" is true for models and unproven for harnesses. Rulo's bet depends on the second.
- INFERENCE: Model choice is being absorbed as a feature inside one harness or gateway (routing to cheaper models is the most common spend control at 31% in VB Pulse). Multi-model use therefore does not imply multi-harness use.
- INFERENCE: The VB Pulse waves are small and self-selected, and their platform shares swing between waves (Microsoft, Google). The direction (provider platforms over independent frameworks) is more reliable than any single percentage.

### Gaps
- Menlo Ventures, Ramp AI Index, OpenRouter, IDC and Gartner survey data on multi-provider or multi-framework use: not retrieved (search budget exhausted; hosts not on the allowlist).
- a16z, ICONIQ, Box, Okta and Databricks originals not opened; figures above come from search snippets or secondary write-ups.
- No source measures how many distinct agent harnesses a single enterprise runs.

## 6. Security and reliability problems that would slow cross-boundary cooperation

### Takeaway
The security record for the dominant protocol is poor and independently measured: most internet-facing MCP servers lack OAuth, registries accept unreviewed packages, and no trust primitive exists for agent-to-agent delegation. Security and compliance doubled in a year as the top blocker to putting agents into production.

### Cited Findings
- [P] Dynamic audit of internet-facing MCP servers (four runs, July 2026): "91.8% of dynamically audited servers lack OAuth authentication"; 68 reportable vulnerabilities in 414 audited servers; 687 tool instances expose shell execution without access controls. Single-author preprint. — [arXiv 2608.00150, 2026-07-31](https://arxiv.org/abs/2608.00150)
- [P] MCP vulnerability dataset (search cutoff February 2026; published at an IEEE SPW 2026 workshop): 24 validated vulnerabilities from 119 records; 87.5% Critical or High; injection and path traversal are 66.7%. — [arXiv 2611.11104, 2026-11-08](https://arxiv.org/abs/2611.11104)
- [P] Scanner reliability: existing scanners flag 96.89% of 64,611 MCP servers as risky, but "less than 50% of sampled alerts are true positives". — [arXiv 2607.11086, 2026-07-13](https://arxiv.org/abs/2607.11086)
- [P] OX Security (published 2026-04-15): arbitrary command execution confirmed on six live production platforms; more than 10 high or critical CVEs; a benign proof of concept submitted to 11 MCP registries was accepted by nine without security review. Its 200,000-server figure is an extrapolation from about 7,000 servers. Anthropic called the STDIO behaviour "expected" and declined to change the protocol. — [VentureBeat, 2026-05-01](https://venturebeat.com/security/mcp-stdio-flaw-200000-ai-agent-servers-exposed-ox-security-audit)
- [P] Named 2026 CVEs: CVE-2026-33980 (Azure Data Explorer MCP Server, 8.3 High), CVE-2026-13341 (Kong Konnect MCP Server, indirect prompt injection), CVE-2026-59726 (Ruflo agent harness, unauthenticated MCP bridge endpoints, 10.0 Critical). — [VentureBeat, 2026-08-25](https://venturebeat.com/security/prompt-injection-ranks-no-1-with-owasp-and-no-12-in-the-incident-record-the-attack-itself-is-invisible-to-a-scan)
- [P] In a corpus of 7,714 LLM security incidents, prompt injection ranks 12th by incident count while experts rank it first; agreement between expert and incident rankings is weak (Cohen's kappa 0.20). "Nobody files an advisory for that, because nobody knows it happened." Exploratory preprint. OWASP's 2026 LLM Top 10 added persistent memory poisoning and MCP tool interface exploitation. — [VentureBeat, 2026-08-25](https://venturebeat.com/security/prompt-injection-ranks-no-1-with-owasp-and-no-12-in-the-incident-record-the-attack-itself-is-invisible-to-a-scan)
- [S] OWASP published its Top 10 for Agentic Applications in December 2025, including ASI02 Tool Misuse, ASI03 Identity and Privilege Abuse and ASI06 Memory and Context Poisoning. OWASP's own page not opened. — [Palo Alto Networks blog](https://www.paloaltonetworks.com/blog/?p=349925)
- [S] Three CVEs in Anthropic's own Git MCP server (CVE-2025-68143, -68144, -68145) were chainable through indirect prompt injection. — [The Register, 2026-01-20](https://www.theregister.com/2026/01/20/anthropic_prompt_injection_flaws/)
- [P] Agent-to-agent trust: "Agent-to-agent delegation needs a trust primitive that does not exist in OAuth, SAML, or MCP." — [VentureBeat, 2026-03-30](https://venturebeat.com/security/rsac-2026-agent-identity-frameworks-three-gaps)
- [P] Microsoft's David Weston: "a canonical thing we're seeing a lot across the board is these MCP servers that are then being connected to a sensitive back end system." — [VentureBeat, 2026-05-04](https://venturebeat.com/technology/microsoft-takes-agent-365-out-of-preview-as-shadow-ai-becomes-an-enterprise-threat)
- [P] LangChain survey (n=1,106, Nov–Dec 2026): "Security and compliance is the most commonly named blocker to deploying agents into production, double from last year" (33% versus 16%). Vendor survey of its own audience. — [LangChain](https://www.langchain.com/state-of-agent-engineering)

### Inferences
- INFERENCE: Every additional boundary an agent crosses adds an injection path. Security teams will prefer fewer, vendor-governed boundaries, which favours single-platform consolidation over emergent cross-provider cooperation.
- INFERENCE: A cooperation layer that reads many agents' context and relays messages between them is itself a high-value injection and exfiltration target. Rulo would carry this burden as a seller.
- INFERENCE: Demand created by these problems is flowing to identity and security vendors (Agent 365, Okta, CrowdStrike, Palo Alto), not to cooperation tooling.

### Gaps
- I did not open OWASP's own documents, NVD entries, or OX Security's report. CVE details come from press coverage.
- The first reported malicious MCP server (postmark-mcp) and Trend Micro's count of 492 unauthenticated servers appeared only in secondary blog snippets; not verified.
- No quantified evidence that security concerns have cancelled or delayed specific cross-organisation agent projects.

## 7. Counter-evidence to A3: walled gardens

### Takeaway
Platform owners are closing the two things a third-party cooperation layer depends on: bulk access to the data where work happens, and cheap access to models from third-party harnesses. The same vendors support open protocols for invocation while restricting the data and economics around them.

### Cited Findings
- [P] Slack API Terms of Service, effective 2025-10-10. Developers may not "use API Data to train a large language model", "bulk export Slack message and file data except where expressly allowed by an additional agreement", or "create persistent copies, archives, indexes, or long-term data stores of other organizations' API Data". "Background data collection or scraping for data unrelated to user queries is prohibited." Developers may not "access our APIs in order to replicate or compete with the Services". — [Slack API Terms of Service](https://slack.com/terms-of-service/api)
- [P] Reuters (2025-06-11), as quoted on Hacker News: Glean told customers the change was "hampering your ability to use your data with your chosen enterprise AI platform." Reuters original not opened. — [Hacker News thread](https://news.ycombinator.com/item?id=44247394)
- [S] Hunton (2025-08-05) reads the change as barring bulk export, persistent indexes and use of the data in large language models. — [Hunton](https://www.hunton.com/privacy-and-information-security-law/salesforce-locks-down-slack-data-time-to-review-your-slack-api-terms)
- [P] Glean's own position (updated 2025-06-12): federated search returns "latency-prone, partial results due to data model mismatches and a lack of unified ranking"; MCP is a "communication protocol" that "doesn't address relevance." — [Glean blog](https://www.glean.com/blog/federated-indexed-enterprise-ai)
- [P] Anthropic, 2026-01-09: "tightened our safeguards against spoofing the Claude Code harness" (Thariq Shihipar), cutting flat-rate subscriptions off from external coding tools such as OpenCode. Anthropic separately cut off xAI's access to Claude through Cursor under its terms against building competing products. — [VentureBeat, 2026-01-09](https://venturebeat.com/technology/anthropic-cracks-down-on-unauthorized-claude-usage-by-third-party-harnesses)
- [P] Anthropic, effective 2026-04-04: Pro and Max subscriptions can no longer power third-party agent tools such as OpenClaw. "Our subscriptions weren't built for the usage patterns of these third-party tools." (Boris Cherny). API keys and pay-as-you-go "extra usage" still work; Claude Code and Claude Cowork stay covered. — [VentureBeat, 2026-04-03](https://venturebeat.com/technology/anthropic-cuts-off-the-ability-to-use-claude-subscriptions-with-openclaw-and)
- [P] Cloud registries "suit organizations whose agents already run on one cloud." — [InfoQ, 2026-12-12](https://www.infoq.com/news/2026/12/cloudsmith-ai-skill-registry/)
- [P] Agent payment protocols: "A danger with competing protocols is that they can create wall gardens, where they only work on specific platforms." — [VentureBeat, 2025-10-15](https://venturebeat.com/ai/google-vs-openai-vs-visa-competing-agent-protocols-threaten-the-future-of-ai)
- [P] Counter to the counter-evidence: Microsoft's registry syncs with AWS Bedrock and Google Cloud, AWS's registry indexes agents "regardless of where they run", and all three hyperscalers plus OpenAI and Anthropic are AAIF members. — [VentureBeat, 2026-05-04](https://venturebeat.com/technology/microsoft-takes-agent-365-out-of-preview-as-shadow-ai-becomes-an-enterprise-threat); [InfoQ, 2026-04-17](https://www.infoq.com/news/2026/04/aws-agent-registry-preview); [InfoQ, 2025-12-23](https://www.infoq.com/news/2025/12/agentic-ai-foundation/)

### Inferences
- INFERENCE: The pattern is "open at the invocation layer, closed at the data and pricing layer". Rulo's proactive features need the closed layer: persistent cross-conversation context from Slack is exactly what Slack's terms prohibit a third party from storing for other organisations' data.
- INFERENCE: Rulo's loops are Claude Code based. The April 2026 change shows a model provider can reprice third-party harness use overnight. Rulo's unit economics depend on a supplier that also sells a competing first-party agent surface.
- INFERENCE: Vendors opening their registries to competitors' agents is a land-grab for the control plane, not evidence of a neutral ecosystem.

### Gaps
- No evidence gathered on Atlassian, Notion or Glean disputes beyond Slack, on Microsoft or Google ecosystem restrictions, or on Salesforce API rate-limit changes specifically. The Slack terms page has no clause that names AI agents.
- Whether the Slack restrictions apply to an app that keeps only its own customer's data inside that customer's deployment needs a lawyer's reading of the full terms; I read excerpts.
- Whether Anthropic's restriction affects Team and Enterprise plans was unclear in the coverage.

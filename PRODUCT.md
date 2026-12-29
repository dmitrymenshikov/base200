# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Stack

Existing static site in `base200/`: plain HTML, CSS, and vanilla JavaScript, no build step and no framework.

## Users

- **Operators** evaluating or self-hosting a VPS/VDS control panel. They arrive to understand what Base200 is and leave having copied the one-line installer or found the exact capability they need.
- **Developers and testers** following the dev build. They look for version status, architecture, and how to build or contribute.

## Product Purpose

Base200 turns an Ubuntu 24+ server into a self-contained hosting panel: one CLI (`base200`), one local Unix-socket API, and a Symfony admin panel. Success for this site is an informed visitor who either installs it on a test machine or reads `README.md` and `openapi.yaml`.

## Positioning

No paid control panel, no external licence server, no hidden dependencies. It installs with one command, works locally, and keeps the panel available even when site services are down.

## Operating Context

Ubuntu 24+ only; current version `0.4.11`; installer `curl -fsSL https://base200.ru/install.sh | sudo bash`; admin panel on port 8888 over https with a self-signed certificate; core state in SQLite; root helper for privileged operations. The product is explicitly in development and must not be presented as production-ready.

## Capabilities and Constraints

- Real capabilities: sites/PHP presets, databases, SFTP, SSL, backups with rotation and download, services, monitoring, web features, security, cron, audit, jobs, settings, diagnostics, self-service password change.
- The site must keep the dev-only warning, the `0.4.11` version, the install command, and the Ubuntu 24+ requirement.
- No Windows or macOS builds exist; no production claims, testimonials, customers, pricing, or benchmarks may be invented.
- Proof material is real: 41 browser-captured panel screens in `templates/screens/`, plus `README.md` and the working panel itself.
- Undecided: which single screen leads the showcase; resolved during surface design from the real catalog.

## Brand Commitments

Name **Base200**. Text logo `BASE200` in caps, ultra-bold (`Arial Black` stack, weight 900), no `B2` mark. The admin panel stays on its dark tokens: near-black ground `#0a0b0d`, lime accent `#b8f24a`, hairline borders, pill controls, restrained Inter-based type, token-driven CSS from `web/public/admin/admin.css`. The public landing `base200/` uses the user-chosen category-standard light SaaS world: light neutral ground with dark ink, lime accent limited to actions and statuses, self-hosted Onest, dark faithful panel windows addressed as `base200.panel` (never host:port addresses). Quality bar named by the user: Stripe, Vercel, Supabase and FastCP, without copying their layouts.

## Evidence on Hand

- `web/templates/admin/*.twig` and `web/public/admin/admin.css` — real panel structure, labels and production CSS tokens for faithful window previews.
- `web/public/admin/admin.css` — authoritative design tokens and component language.
- `README.md`, `CHANGELOG.md`, `openapi.yaml` — verified capability facts.
- `base200/` — the landing under redesign; panel previews there are labelled synthetic.

## Product Principles

1. Show the product faithfully: exact capability names and panel windows built from the admin CSS and templates, labelled as synthetic where data is invented.
2. Be honest about development status: the warning is part of the offer, not small print to hide.
3. One dominant action — install — with documentation as the second path.
4. Inherit the panel's design system instead of inventing a second identity.
5. Serve operators first, developers immediately after, in one continuous reading order.

## Accessibility & Inclusion

Russian-language interface; skip link, visible focus rings, keyboard-operable copy button, reduced-motion support, and readable contrast are existing requirements of the incumbent site and must survive the redesign.

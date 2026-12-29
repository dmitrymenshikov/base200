---
name: Base200 Landing
description: Light category-standard SaaS landing around a faithful dark Base200 admin window.
colors:
  canvas: "#f5f7f4"
  surface: "#ffffff"
  surface-muted: "#f0f3ef"
  ink: "#0f1512"
  ink-secondary: "#48534d"
  ink-tertiary: "#5f6a64"
  hairline: "#e1e7e1"
  hairline-strong: "#cbd4cd"
  lime: "#b8f24a"
  lime-bright: "#c6f86a"
  lime-deep: "#3f650b"
  lime-tint: "#e9f8cc"
  amber-bg: "#fff9e7"
  amber-line: "#ead58f"
  amber-ink: "#6d500e"
  panel-ground: "#0a0b0d"
  panel-surface: "#121417"
  panel-line: "#262b33"
  panel-ink: "#f4f6f8"
  panel-ok: "#5be0a0"
  panel-warn: "#f5c86b"
  panel-info: "#7ab8ff"
typography:
  display:
    fontFamily: "Onest, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif"
    fontSize: "clamp(38px, 4.45vw, 58px)"
    fontWeight: 800
    lineHeight: 1.03
    letterSpacing: "-0.038em"
  headline:
    fontFamily: "Onest, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif"
    fontSize: "clamp(30px, 3.35vw, 44px)"
    fontWeight: 800
    lineHeight: 1.08
    letterSpacing: "-0.035em"
  title:
    fontFamily: "Onest, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif"
    fontSize: "clamp(22px, 2.3vw, 30px)"
    fontWeight: 800
    lineHeight: 1.15
    letterSpacing: "-0.03em"
  body:
    fontFamily: "Onest, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif"
    fontSize: "16px"
    fontWeight: 400
    lineHeight: 1.6
  label:
    fontFamily: "Onest, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif"
    fontSize: "12px"
    fontWeight: 600
    lineHeight: 1.4
  mono:
    fontFamily: "ui-monospace, 'SF Mono', SFMono-Regular, Menlo, Consolas, monospace"
    fontSize: "12px"
    fontWeight: 500
    lineHeight: 1.6
  wordmark:
    fontFamily: "'Arial Black', 'Helvetica Neue', Arial, sans-serif"
    fontSize: "19px"
    fontWeight: 900
    lineHeight: 1
    letterSpacing: "0.055em"
rounded:
  xs: "9px"
  sm: "10px"
  md: "12px"
  lg: "16px"
  xl: "20px"
  pill: "999px"
spacing:
  xs: "4px"
  sm: "8px"
  md: "16px"
  lg: "24px"
  xl: "32px"
  "2xl": "48px"
  "3xl": "64px"
  section: "clamp(64px, 7.5vw, 104px)"
components:
  copy-button:
    backgroundColor: "{colors.lime}"
    textColor: "{colors.panel-ground}"
    rounded: "{rounded.pill}"
    padding: "0 15px"
    height: "42px"
    typography: "{typography.label}"
  header-install:
    backgroundColor: "{colors.ink}"
    textColor: "#ffffff"
    rounded: "{rounded.pill}"
    padding: "0 14px"
    height: "34px"
  screen-tab-active:
    backgroundColor: "{colors.ink}"
    textColor: "#ffffff"
    rounded: "{rounded.pill}"
    padding: "0 14px"
    height: "34px"
  install-command:
    backgroundColor: "#0c110e"
    textColor: "#eaf0e8"
    rounded: "{rounded.lg}"
    padding: "8px 8px 8px 15px"
  dev-note:
    backgroundColor: "{colors.amber-bg}"
    textColor: "{colors.amber-ink}"
    rounded: "13px"
    padding: "11px 14px"
  panel-window:
    backgroundColor: "{colors.panel-ground}"
    textColor: "{colors.panel-ink}"
    rounded: "18px"
    padding: "0"
---

# Design System: Base200 Landing

## Overview

**Creative North Star: "The Open Spec Sheet"**

The landing page is a light, quiet product sheet with one dark instrument mounted on it. Copy, facts, command lines and sections stay on a neutral paper field; the Base200 admin panel appears as a faithful dark window embedded in that field. The contrast between the two worlds is the visual idea: approachable documentation around a serious product surface.

The page keeps the category-standard SaaS reading order the user chose — header, plain statement of what the product is, install command, product window, facts strip, features, architecture, terminal, FAQ, install close. Expression comes from typographic discipline, exact spacing, a single lime action accent, self-hosted Onest with full Cyrillic coverage, and the dark panel window drawn with the admin's real token vocabulary. Decorative effects are not part of the system: no gradient text, no glass, no grid textures, no invented imagery.

**Key Characteristics:**
- Light green-tinted neutral ground with white surfaces and hairline rules.
- One lime accent reserved for the install action, active states, focus and live status.
- A dark admin-token panel window embedded at the hero, in feature evidence and in the terminal block.
- Self-hosted Onest for the product voice; the ultra-bold Arial Black wordmark is the sole display exception.
- Soft diffused depth only on interface windows and the architecture card.
- Synthetic panel data is always labelled `демо` and backed by an explanatory caption.

## Colors

The palette splits into two linked worlds: a restrained light page, and the product's dark admin palette carried unchanged from `web/public/admin/admin.css`.

### Primary
- **Action Lime** (`#b8f24a`): primary copy button, active panel navigation, panel primary controls, live status dots and focus rings on dark surfaces. Hover lifts to **Action Lime Bright** (`#c6f86a`); **Lime Deep** (`#3f650b`) is the accessible text-link accent on light surfaces; **Lime Tint** (`#e9f8cc`) fills the tick marks in feature lists.

### Secondary
- **Dev Amber** (`#fff9e7` background, `#ead58f` line, `#6d500e` ink, `#b27a17` icon): the honest development warning. It appears in the hero note and the dark install panel, never as decoration.
- **Panel Ink and Status** (`#f4f6f8`, `#5be0a0`, `#f5c86b`, `#7ab8ff`): text and status colours inside the dark panel preview only.

### Neutral
- **Page Canvas** (`#f5f7f4`) and **Surface** (`#ffffff`): section grounds; **Muted Surface** (`#f0f3ef`) for the tab track.
- **Ink** (`#0f1512`), **Ink Secondary** (`#48534d`), **Ink Tertiary** (`#5f6a64`): headings, body and metadata.
- **Hairline** (`#e1e7e1`) and **Hairline Strong** (`#cbd4cd`): borders, dividers and inactive controls.
- **Panel Ground** (`#0a0b0d`), **Panel Surface** (`#121417`), **Panel Line** (`#262b33`): the embedded admin window.

### Named Rules
**The Lime Is the Action Rule.** Lime appears only on a primary action, an active state, a focus ring or a live indicator. It never fills large decorative regions or tints body text.

**The Dark Window Rule.** The panel preview keeps the admin palette (`#0a0b0d`, `#121417`, `#262b33`, `#b8f24a`) inside the light page; it is never lightened or re-skinned to match the landing.

**The Demo Label Rule.** Invented panel figures stay visibly marked: the `демо` chip sits inside the preview and the caption reads «Демо-данные: пример интерфейса панели.».

## Typography

**Display Font:** Onest (with system sans fallback)
**Body Font:** Onest (same variable family, 400–900)
**Label/Mono Font:** system monospace stack (`ui-monospace`, SF Mono, Menlo, Consolas) for commands, paths and values
**Wordmark Font:** Arial Black (`900`), uppercase `BASE200` only

**Character:** Onest gives the Russian copy a clean, slightly geometric technical voice with full Cyrillic coverage; monospace is reserved for commands, paths and measured values, never running prose. The wordmark is a fixed brand stamp, not a display face for headings.

### Hierarchy
- **Display** (800, `clamp(38px, 4.45vw, 58px)`, 1.03, `-0.038em`): the single hero H1, balanced over three lines at desktop.
- **Headline** (800, `clamp(30px, 3.35vw, 44px)`, 1.08, `-0.035em`): section H2s (Возможности, Как устроен доступ, Команды в терминале, Вопросы, Установка на Ubuntu 24+).
- **Title** (800, `clamp(22px, 2.3vw, 30px)`, 1.15, `-0.03em`): feature block H3s; smaller 16px/700 H3s in the hairline feature list.
- **Body** (400, 16px, 1.6, max 46–56ch for leads): long-form paragraphs and lede text; feature body items sit at 13.8–15.5px with 1.5–1.58 line height.
- **Label** (600, 11–12.5px, 1.35): facts strip labels, panel chrome labels, button and tab text.
- **Mono** (500, 11–12px, 1.5–1.7): install commands, CLI strip, terminal output and code tokens; inline code is `0.86em` with a 5px radius in body prose.

### Named Rules
**The Wordmark Exception Rule.** Arial Black is used for `BASE200` in the header, panel sidebar and footer, and nowhere else. Headings always use Onest.

**The Command Mono Rule.** Monospace is for code, paths, commands and numeric readouts; prose, headings and buttons stay in Onest.

## Layout

The page uses a single 1240px outer wrap with 20px inline padding (16px at ≤600px), yielding a 1200px content column on desktop. Sections alternate between the green-neutral canvas and white surfaces, separated by generous vertical rhythm (`clamp(64px, 7.5vw, 104px)` per section). The hero is a two-column split (`0.94fr / 1.06fr`, gap `clamp(32px, 4.4vw, 58px)`); the product window sits on the right and the install action on the left. The facts strip is a four-column hairline grid; feature blocks alternate copy and dark evidence windows; secondary features form a 3-column hairline text grid; the security section pairs a 1.02/0.98 copy-and-diagram split; CLI and install close use ~1:1 splits; FAQ uses a 0.72/1.28 split.

Breakpoints step at 1040px (single-column hero and sections, hero demo capped at 780px), 900px (2-column facts and feature list, single-column section heads), 780px (mobile menu toggle, panel sidebar hidden, single-column panel cards), 600px (stacked commands, 2-column facts, compact panel controls), and 420px (single-column footer). The hero panel preview keeps a fixed 534px height (38px topbar + 496px screen) above 1040px so tab switches never jump; each tab's content balances inside the 470px content box, and below 1040px the frame grows with its content.

## Elevation & Depth

The light page is flat. Depth is expressed through hairline borders and tonal surface differences, never glass or blur. Soft diffused shadows belong only to dark interface windows and the architecture card, so they read as inset objects on the paper.

### Shadow Vocabulary
- **Window Lift** (`0 32px 70px -34px rgba(10, 15, 12, 0.55), 0 10px 24px -18px rgba(10, 15, 12, 0.3)`): hero browser window.
- **Feature Lift** (`0 28px 60px -34px rgba(10, 15, 12, 0.45), 0 8px 20px -16px rgba(10, 15, 12, 0.25)`): feature evidence windows.
- **Command Lift** (`0 16px 32px -24px rgba(10, 15, 12, 0.65)`): light-section install bar.
- **Diagram Lift** (`0 24px 50px -38px rgba(10, 15, 12, 0.35)`): architecture card.

### Named Rules
**The Window Lift Rule.** Shadows appear only under interface windows, the install bar and the architecture card; section blocks and text columns stay flat on hairlines.

## Shapes

Form language is restrained and consistent: pills (`999px`) for every action, tab, chip and segmented control; 16–18px radii for cards, command bars and browser windows; 9–12px for nested panel surfaces, fields and buttons; 13px for the amber development note. Circles are reserved for status dots, avatars and icon buttons. Corners are never clipped or cut into decorative silhouettes.

## Components

### Buttons
- **Shape:** Full pills (`999px`).
- **Primary Copy:** lime (`#b8f24a`) background, near-black (`#0a0b0d`) text, minimum height 42px, 0 15px padding, 13px/700 label with 16px copy/check icon pair. Hover shifts to `#c6f86a`; active nudges 1px down; the copied state swaps to lime-tinted glass-free fill (`rgba(184,242,74,.14)`), lime text and a check icon for 2.8s.
- **Header Install:** ink (`#0f1512`) background, white text, 34px height, 0 14px padding; hover `#24312a`.
- **Tabs:** 34px pill buttons in a muted track (`#e9ede8`); active is ink with white text; inactive text `#48534d` with hover `#dde4dc`.
- **Focus:** 2px outline in `#3f650b` on light surfaces; switches to `#b8f24a` inside dark sections, browser windows and terminal.

### Inputs / Details
- No page-level form inputs exist. Native `<details>` FAQ rows use a 17px summary padding, hairline dividers, plus-to-cross rotation and a 14px/1.6 answer body.

### Cards / Containers
- **Dark Panel Window:** `#0a0b0d` ground, 18px radius, hairline `#1d2620` border, 38px browser bar with traffic dots, centred URL pill (`base200.panel/…`) and `local API` tag. Inside: 150px sidebar, 38px topbar, dense 9–12px UI typography, metrics, SVG chart, service list, site tiles, tables, policies and archives.
- **Facts Strip:** white full-bleed band with hairline top/bottom borders; 4 columns, vertical hairline dividers on items 2–4, 12px labels and 15px bold values.
- **Feature Evidence:** dark browser windows (`base200.panel/sites`, `base200.panel/backups`) alternate beside copy; 3-column hairline text grid below.
- **Architecture Card:** white 20px-radius card with card caption, node boxes (12px radius), a dark root node with lime `root` chip, and 34px vertical connectors with monospace annotations.
- **Terminal:** dark 18px-radius window with 38px bar, monospace 11.5px/1.7 output; wraps long output on mobile instead of clipping.
- **Dev Notes:** amber-tinted note blocks with 13px radius, flame SVG icon, bold «Только для разработки» and plain factual text; duplicated in hero and install close by intent.

### Navigation
- Desktop: sticky translucent light header (90% canvas, 12px backdrop blur), 68px row with 19px Arial Black wordmark, pill hover links, GitHub circle icon, mono version pill `0.4.10`, and ink install pill. Mobile ≤780px: 36px square menu button toggles a dropdown panel; Escape and outside click close it, focus returns to the toggle.

## Do's and Don'ts

### Do:
- **Do** keep lime `#b8f24a` on the primary action, active states, focus and live status only.
- **Do** embed the admin palette dark window (`#0a0b0d` ground, `#121417` surface, `#262b33` hairlines) as the only product visual.
- **Do** label synthetic panel data with the `демо` chip and the caption «Демо-данные: пример интерфейса панели.».
- **Do** use `base200.panel/...` for every demo address; never host:port addresses like `web-01:2050/sites`.
- **Do** self-host Onest with Cyrillic, Cyrillic-ext, Latin and Latin-ext subsets; keep the Arial Black wordmark as the only display exception.
- **Do** keep body copy between 46ch and 56ch, headings tight (`-0.03em` to `-0.038em`) and sections on the 64–104px vertical rhythm.
- **Do** keep all four panel tabs inside the fixed 534px hero frame on desktop with no clipping; content must balance inside the 470px inner box.

### Don't:
- **Don't** put the lime accent on large decorative fills, headings or body copy.
- **Don't** add decorative grid-line or gradient backgrounds; depth belongs only to interface windows.
- **Don't** use glassmorphism, gradient text, hard offset shadows or fake physical textures.
- **Don't** invent customers, prices, benchmarks or production claims; the 0.4.10 dev-only warning stays in the hero and install close.
- **Don't** use Arial Black for headings or the system sans display voice; Onest carries the page.
- **Don't** use emoji or unicode glyphs as icons; icon SVGs share 1.8–2.2 stroke with round caps.
- **Don't** let the mobile panel preview clip its tab content; below 1040px the frame uses auto height with the sidebar hidden.

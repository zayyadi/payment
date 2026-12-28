# Mobile app visual design: research and starter system

**Status:** Research note, input to product decisions. Not an ADR.
**Date:** 2026-12-26
**Scope:** How the consumer NGN wallet and P2P app (iOS and Android) should look and feel: trust, brand, colour, type, motion, receipts, tokens, and a workflow for a team of three engineers with no full-time designer.
**Out of scope:** Interaction flows, information architecture, security controls. Those are covered in separate research notes.

How to read this:
- Every factual claim has a source and the date it was published or accessed. "Accessed 2026-12-26" means the page has no clear publication date.
- **[Verified]** means I checked it myself in this research, for example by parsing font files or computing contrast ratios.
- **[Unverified]** or **[Secondary]** means the claim comes from a search summary, a third-party summary, or a page I could not open. Several primary pages returned HTTP 403 to automated fetches: Medium (Wise Design), Fast Company, Creative Review, revolut.com, moniepoint.com, and paystack.com/blog. Claims about those pages are marked.
- Recommendations are my judgement and are labelled as recommendations.

---

## 1. Executive summary

A Nigerian money app has a specific problem. Fake "payment successful" screenshots and fake bank alerts are a common fraud ([Dubawa, accessed 2026-12-26](https://dubawa.org/how-to-identify-fake-bank-alerts-generated-by-flash-fund-apps/); [Sahara Reporters, 2026-09-20](https://saharareporters.com/2026/09/20/investigation-how-online-platform-slipcraft-helps-scammers-fake-transfers-generate)). The market is also crowded with purple and green brands. The visual system therefore has to do two jobs: look calm and credible, and make the real state of a payment impossible to misread. Decoration is secondary to both.

### Must (v1 blockers)

1. **Show every payment state the backend has.** `INITIATED`, `PENDING`, `AWAITING_CONFIRMATION`, `SUCCEEDED`, `FAILED` and `REVERSED` each need a colour, an icon, and a text label. Never use colour alone ([Apple HIG Color, updated 2025-12-16](https://developer.apple.com/design/human-interface-guidelines/color)). `AWAITING_CONFIRMATION` must never look like success (AGENTS.md Golden Rule 3).
2. **Use tabular (fixed-width) figures for every amount**, with a font that actually contains ₦ (U+20A6). Many popular open-source fonts do not include it (§5, [Verified]).
3. **Meet WCAG 2.2 AA contrast.** Text needs 4.5:1, or 3:1 for large text. Meaningful non-text UI needs 3:1. Do this in both light and dark mode ([W3C SC 1.4.3](https://www.w3.org/WAI/WCAG22/Understanding/contrast-minimum.html), [SC 1.4.11](https://www.w3.org/WAI/WCAG22/Understanding/non-text-contrast)). The starter tokens in §12 already pass ([Verified]).
4. **Support Dynamic Type on iOS and font scaling on Android** up to accessibility sizes, especially on amount screens ([Apple HIG Typography, updated 2025-12-16](https://developer.apple.com/design/human-interface-guidelines/typography)).
5. **Make receipts verifiable, not just pretty.** Every shared receipt carries a reference and a way to check it inside the app or on a verify page. A screenshot by itself proves nothing (§10).
6. **Respect Reduce Motion (iOS) and Remove animations (Android).** No information may be carried by motion alone ([Apple HIG Motion, updated 2025-09-09](https://developer.apple.com/design/human-interface-guidelines/motion)).
7. **Keep touch targets at least 44×44 pt (iOS) or 48×48 dp (Android).** The WCAG 2.2 AA floor is 24×24 CSS px ([W3C SC 2.5.8](https://www.w3.org/WAI/WCAG22/Understanding/target-size-minimum.html)).

### Should

8. **Lead with neutral colours and use one brand accent sparingly.** Do not pick purple or a mid-green as the primary brand colour (§3).
9. **Use platform-native navigation chrome with a branded content layer.** That means native tab bars, sheets and keyboards. Do not imitate Liquid Glass in the content layer (§11).
10. **Keep design tokens in DTCG 2025.10 JSON as the single source of truth**, generated into Swift, Kotlin and Figma with Style Dictionary (§12, §13).
11. **Use haptics only from the platform's semantic set.** Use success, error or warning on iOS and CONFIRM or REJECT on Android. Fire them only at terminal payment outcomes (§8).
12. **Use skeletons for list and balance loads between about 1 and 10 seconds.** Use an explicit status screen for anything longer, such as a PSP inquiry (§9).

### Could

13. A custom or customised typeface, including a custom ₦ glyph. Kuda did this in its 2026 rebrand ([Secondary](https://www.creativereview.co.uk/digital-bank-kuda-rebrand-barkas/)).
14. An ownable illustration system and a single signature success animation.
15. Android dynamic colour (Material You) for chrome only. Never apply it to money semantics.

---

## 2. What makes a fintech UI read as trustworthy, not "scammy"

### Evidence

- **People judge looks first, and finance gets judged hardest.** In the Stanford Web Credibility study, 46.1% of participants' comments mentioned design or look. The share was highest for finance sites at 54.6% ([Stanford guidelines](https://credibility.stanford.edu/guidelines), via [ClickZ report, 2002](https://clickz.com/study-for-site-cred-looks-matter/56564/)). [Secondary] I could not open the original 2002 report. The study is about websites, not apps.
- **Aesthetics increase trust in mobile banking**, with moderators. One study found design aesthetics positively influence perceived usefulness and trust, moderated by persuasion knowledge ([IJBM 2019](https://emerald.com/insight/content/doi/10.1108/IJBM-12-2018-0337/full/html)). A two-study paper with n=491 in the second study found aesthetics increase "system trust" and intention to adopt mobile banking in France ([IJRDM 2021, doi 10.1108/IJRDM-04-2021-0159](https://www.emerald.com/insight/content/doi/10.1108/IJRDM-04-2021-0159/full/html)). [Unverified] I read the abstracts only, not the effect sizes.
- **Good design cannot rescue a low-credibility product.** Pariera, as summarised in [Stanford Web Credibility Project, Wikipedia](https://Www.Wikipedia.org/wiki/Stanford_Web_Credibility_Project). [Secondary]
- **Visual inconsistency reads as a security risk.** A practitioner article attributes this to Baymard Institute ([designer-daily](https://www.designer-daily.com/fintech-design-building-trust-in-digital-banking-213680)). [Secondary, weak] I treat this as plausible but uncited.
- **Paystack's own approach.** Paystack writes down its design principles and keeps them visible company-wide ([Paystack blog, Aug 2023](https://paystack.com/blog/engineering-design/design-principles)). On its checkout redesign, Paystack said that changing a familiar design too drastically "could confuse customers and lose us brand value" ([Increment](https://increment.com/internationalization/paystack-building-a-better-checkout/)). [Secondary, from a search snippet]

### Recommendation: trust signals and scam signals

| Reads as trustworthy | Reads as scammy or cheap |
|---|---|
| One consistent type family. Amounts in tabular figures, aligned to the right. | Mixed fonts, amounts that jiggle while updating, inconsistent ₦ placement ("N", "NGN", "₦" all in use) |
| Calm neutral surfaces. Colour reserved for state and one call to action. | Gradients everywhere, several competing accents, neon on black |
| Every state named in words ("Awaiting bank confirmation") | Ambiguous spinners, "Processing..." with no end, green ticks before money has moved |
| Exact amounts with fees shown before confirmation | Rounded or abbreviated amounts on confirmation screens ("₦1.2k") |
| Recipient's verified account name shown prominently before Send | Only a phone number or tag shown |
| Restrained celebration | Confetti, slot-machine motion, countdown pressure, "You won!" language |
| Same component behaves the same way everywhere | One-off screens built for a campaign |

The "scammy" column partly overlaps with the visual language of fake-alert generator apps and loan-shark apps. Those apps imitate success screens. Our success screen should rely on details a forger cannot easily copy: a server reference, a verify link or QR, and an in-app status that can be checked.

---

## 3. Brand differentiation in the Nigerian market

### What the leaders do

| Brand | Observed visual identity | Source and confidence |
|---|---|---|
| Kuda | Purple since its 2019 launch. A 2026 rebrand by Barkas kept purple, added complementary colours, a geometric uppercase wordmark inspired by Nigerian art and architecture, a custom typeface (Kuda Modena) and a custom Naira sign. | [Creative Review](https://www.creativereview.co.uk/digital-bank-kuda-rebrand-barkas/), [It's Nice That](https://www.itsnicethat.com/articles/barkas-kuda-graphic-design-project-131026). [Secondary] Both pages returned 403, so these details come from search summaries. |
| PalmPay | Purple. Its festive "Purple December" campaign is built on the colour. | [Brand Spur, 2026-11-30](https://brandspurng.com/2026/11/30/fintech-brand-war-december-opay-moniepoint/), [AllAfrica, 2026-01](https://allafrica.com/stories/202601090399.html) |
| OPay | Green (the green POS terminal). New "O" loop logo in July 2023. | [Nairametrics, 2023-07-26](https://nairametrics.com/2023/07/26/to-mark-its-5-year-anniversary-opay-unveils-new-logo). Green is [Secondary]: I found no official hex value. |
| Moniepoint | Blue and navy palette. New logo announced in Nov 2025. | [Moniepoint blog](https://moniepoint.com/blog/moniepoints-new-logos) (403). Colour is [Secondary, weak] ([logotyp.us](https://logotyp.us/logo/moniepoint/)). |
| Paystack | Brand typefaces A2 Boing Semibold and Graphik. Rooster mascot "Chairman" built with shape language. | [Paystack shape language post, Sept 2023](https://paystack.com/blog/engineering-design/shape-language). [Secondary] |
| Nubank (global reference) | Purple. Proprietary NuSans with Display and Text cuts. The Text cut was built with metrics close to the previous app font so layouts would not break. | [Nubank blog](https://blog.nubank.com.br/nu-sans/), [Design Compass, 2026-11-24](https://designcompass.org/en/2026/11/24/nubank-rebrand-nu-sans/). [Secondary] Fast Company's "purple is everywhere in fintech" piece returned 403. |
| Monzo | Hot coral with navy and soft white. Hero typeface Oldschool Grotesk plus functional Monzo Sans. Moved away from generic corporate illustration. | [Monzo blog, 2022-10-17](https://monzo.com/blog/weve-had-a-little-makeover). [Verified, fetched] |
| Wise | Single lime-green accent on cream, with forest green as the ink colour. Proprietary Wise Sans with Inter fallback. Colour refresh tested with a colour-blindness simulator. | [Wise Design, Medium](https://medium.com/@therealstephsmith/accessible-but-never-boring-part-1-ec8222f1f364) (403). Hex values come only from third-party extractions. [Secondary] |
| Cash App | Custom typefaces (CashMarket, then Cash Sans, 2025). Late-2025 refresh covering typography, motion and 3D imagery. | [Design Compass, 2025-12-03](https://designcompass.org/en/2025/12/03/cash-apps-new-design-language-and-ai-moneybot/). [Secondary] |

### Recommendation

- **Purple** is taken by Kuda, PalmPay and Nubank, and **green** by OPay. Don't choose either as the primary brand hue. Green still has to exist as the semantic "money in / success" colour, so a green brand would also blur meaning.
- **Mid blue** is generic bank territory and close to Moniepoint. It is safe but hard to own.
- **Directions worth testing** (open decision §15): a warm marigold or saffron accent on near-black ink, which is what the starter tokens use; a terracotta or clay accent; or a deep teal. Each has a semantic clash to manage. Marigold is near "pending" amber, terracotta is near "error" red, and teal is near "success" green. The starter set handles the marigold clash in two ways. Brand marigold appears only as a *fill* behind ink text, never as text on white (it fails contrast at 1.80:1, [Verified]). "Pending" uses a darker, browner amber plus a clock icon.
- **Express "Nigerian" through craft, not colour.** Kuda drew on Nigerian art and architecture for letterforms. For a small team, more practical options are a custom ₦ glyph, pattern or illustration language, and copy tone. These are cheaper than a new palette and harder to copy.

---

## 4. Colour system

### Evidence

- Apple: don't use the same colour to mean different things. Supply light, dark and **increased-contrast** variants for every custom colour. Don't rely on colour alone; add text labels or glyph shapes. Colour meanings differ across cultures, for example red means "up" in Chinese stock charts ([Apple HIG Color, updated 2025-12-16](https://developer.apple.com/design/human-interface-guidelines/color)). [Verified, fetched]
- Apple, Liquid Glass era: apply colour sparingly to glass controls. Colour the *background* of the single primary action, not several controls ([same page](https://developer.apple.com/design/human-interface-guidelines/color)).
- Material 3 builds tonal palettes from a source colour: primary, secondary, tertiary, neutral and neutral-variant. Each role has an "on" partner, and there are surface-container roles for layering ([Android color guide](https://developer.android.com/design/ui/mobile/guides/styles/color); [Material blog, 2023-03-23](https://material.io/blog/tone-based-surface-color-m3)). [Secondary, summarised]
- Stripe built its accessible palette in CIELAB, a perceptually uniform colour space, so every hue follows the same lightness curve. "Any two colors five or more levels apart" pass for small text ([Stripe, 2019-10-15](https://stripe.com/blog/accessible-color-systems)). [Verified, fetched]
- Colour-vision deficiency affects about 8% of men and 0.5% of women of European ancestry. A 2025 global meta-analysis pooled about 4.4% of men and 0.6% of women, with deutan (green-weak) the most common type ([PubMed 2012](https://pubmed.ncbi.nlm.nih.gov/22472762/); [MedlinePlus](https://medlineplus.gov/genetics/condition/color-vision-deficiency)). I found no Nigeria-specific prevalence figure. Red/green money semantics are the worst-case pair for these users.

### Recommendation: semantic money colours

| Meaning | Backend states | Colour role | Must also have |
|---|---|---|---|
| Money in, completed | `SUCCEEDED` (credit) | `money.in` (green) | "+" sign, arrow-down-into-wallet icon, "Received" label |
| Money out, completed | `SUCCEEDED` (debit) | `text.primary` (neutral, **not red**) | "−" sign, arrow-out icon, "Sent" label |
| In progress | `INITIATED`, `PENDING` | `status.pending` (dark amber) | Clock icon, "Processing" label |
| Unknown outcome | `AWAITING_CONFIRMATION` | `status.pending` with a distinct icon | Hourglass or question-clock icon. Copy: "Waiting for bank confirmation. We'll update you. Don't resend." |
| Failed | `FAILED` | `status.danger` | Cross icon, "Failed", plus whether money left the wallet |
| Reversed / refunded | `REVERSED` | `status.info` (blue) | Return-arrow icon, "Reversed: ₦X returned to wallet" |

My reasoning for neutral outflows: red should mean "something went wrong". If every ordinary payment is red, users learn to ignore red, and colour-blind users can't tell outflows from failures anyway. This is a design judgement. I found no study on it.

- **Brand colour never carries state.** Keep `brand.*` and `status.*` token groups separate so a later brand refresh cannot change what a status colour means.
- **Ship increased-contrast variants** (an iOS requirement above) at least for text and status roles.
- **Dark mode is in v1.** Many Android users run system dark mode, and Apple says to provide both appearances even if you ship one ([Apple HIG Color](https://developer.apple.com/design/human-interface-guidelines/color)). Use off-black (`#0B0D10`), not pure black, and lighter, desaturated status hues. See §12 for values and contrast checks.
- **Android dynamic colour:** if adopted, use it only for chrome accents. Hard-code (via tokens) every money and status role.

---

## 5. Typography and numerals

### Evidence

- Apple: the default iOS body size is 17 pt and the minimum is 11 pt. Avoid Ultralight, Thin and Light weights. Use as few typefaces as possible. Custom fonts must implement Dynamic Type and Bold Text the way system fonts do ([Apple HIG Typography, change log 2025-12-16](https://developer.apple.com/design/human-interface-guidelines/typography)). [Verified, fetched]
- SwiftUI `Text.monospacedDigit()` switches digits to fixed width and leaves other characters proportional. It does nothing if the font lacks fixed-width digits (iOS 15+) ([Apple docs](https://developer.apple.com/documentation/swiftui/text/monospaceddigit())). [Verified, fetched]
- Jetpack Compose `TextStyle.fontFeatureSettings` takes CSS `font-feature-settings` syntax, so `"tnum"` turns on tabular figures ([Android docs](https://developer.android.com/reference/kotlin/androidx/compose/ui/text/TextStyle)). [Verified, fetched]
- Nubank designed NuSans Text with metrics close to its previous app font so the switch would not break layouts ([Design Compass, 2026-11-24](https://designcompass.org/en/2026/11/24/nubank-rebrand-nu-sans/)). [Secondary] The lesson: pick a font whose metrics you can live with for a long time.

### ₦ glyph and tabular-figure audit [Verified]

I downloaded each variable font from the `google/fonts` GitHub repo (main branch, 2026-12-26). I parsed the `cmap` table for U+20A6 and the `GSUB` feature list for `tnum`. I also measured whether the default digits are already the same width (`hmtx`). Scripts are in the session scratchpad and are not committed.

| Font (Google Fonts, OFL) | Has ₦ U+20A6 | Has `tnum` feature | Default digits |
|---|---|---|---|
| **Inter** | Yes | Yes | Proportional (turn on `tnum`) |
| **Roboto** | Yes | Yes | Tabular by default |
| **Noto Sans** | Yes | Yes | Tabular by default |
| **Plus Jakarta Sans** | Yes | Yes | Proportional |
| **Public Sans** | Yes | Yes | Proportional |
| **Work Sans** | Yes | Yes | Proportional |
| **Space Grotesk** | Yes | Yes | Proportional |
| **IBM Plex Sans** | Yes | No | Tabular by default |
| Manrope | **No** | Yes | n/a |
| DM Sans | **No** | No | Proportional |
| Geist | **No** | Yes | n/a |
| Figtree, Onest, Outfit, Sora, Instrument Sans, Hanken Grotesk | **No** | (varies) | n/a |

Several fonts popular in fintech UI kits (Manrope, DM Sans, Geist, Figtree, Outfit, Sora) **lack ₦**. On a device, ₦ would then fall back to a system font and look visibly different. Re-check before shipping any font, because glyph sets change between releases. The system fonts SF Pro (iOS) and Roboto (Android) both render ₦, and Roboto is verified above. I did not parse SF Pro.

### Recommendation

- **v1 default: system fonts.** Use SF Pro on iOS (with `.monospacedDigit()` on amounts) and Roboto on Android (digits are tabular by default; add `"tnum"` anyway to be explicit). This gives free Dynamic Type and Bold Text support, no licensing work, and guaranteed ₦.
- **For one brand voice across platforms:** Inter or Plus Jakarta Sans for UI, with `tnum` on all amounts. Wire Dynamic Type yourself (`UIFontMetrics` / `relativeTo:`) and use `sp` units on Android.
- **Amount formatting rules** (one shared formatter, fed by the backend's `amount_kobo`):
  - Write `₦` with no space before the number: `₦12,500.00`. Use comma thousands separators. Always show two decimals on confirmation screens and receipts.
  - The amount hero may set kobo smaller, for example `₦12,500` with `.00` at about 60% size. Never drop kobo on a confirm or receipt screen.
  - Signs: use `+₦5,000.00` for inflows and `−₦5,000.00` (true minus U+2212) for outflows in lists.
  - Format at the edge from int64 kobo. Never format from floats (AGENTS.md rule 9).

### Amount display hierarchy

1. **Hero (balance, amount being sent):** display size (34 to 40 pt), semibold, tabular, high-contrast text colour. Never brand colour.
2. **Supporting line:** what it is and who it's for ("to Adaeze Okafor · GTBank ••4821") in body size, secondary colour.
3. **List amounts:** body or headline size, aligned right, tabular, sign plus semantic colour.
4. **Fees and totals:** on the confirm screen, list `Amount`, `Fee` and `Total debit` as rows. Make the total the strongest.
5. **Balance hide/reveal:** an eye toggle that replaces digits with `₦ ••••••`, keeping the width stable. Remember the user's choice.

---

## 6. Iconography and illustration

- **Icons:** use SF Symbols on iOS. They scale with Dynamic Type and match font weights ([Apple HIG Typography](https://developer.apple.com/design/human-interface-guidelines/typography)). Use Material Symbols on Android. If one cross-platform set is required, pick a single open set with matching stroke and weight, for example Phosphor or Lucide. Both licences need checking before adoption ([Unverified]; per AGENTS.md, new dependencies need an ADR).
- **Status icons must differ in shape, not only colour:** check, clock, hourglass, cross, return-arrow.
- **Illustration:** Monzo dropped "flat, geometric corporate styles with generic people" for illustration with personality ([Monzo blog, 2022-10-17](https://monzo.com/blog/weve-had-a-little-makeover)). Cash App moved to 3D imagery ([Design Compass, 2025-12-03](https://designcompass.org/en/2025/12/03/cash-apps-new-design-language-and-ai-moneybot/), [Secondary]).
  - **Recommendation for v1:** no people illustrations. They are costly to commission well and easy to get wrong culturally. Use a small set of 6 to 8 spot illustrations (empty wallet, no transactions, offline, success, error, KYC) in one flat 2-colour style drawn from the token palette, commissioned once from a freelance illustrator. Avoid stock "Afro-futurist" packs that competitors also use.

---

## 7. Motion

### Evidence

- Apple: add motion purposefully. Make it optional and never the only carrier of information. Keep feedback brief and precise. Avoid motion on frequent interactions. Let people cancel it ([Apple HIG Motion, updated 2025-09-09](https://developer.apple.com/design/human-interface-guidelines/motion)). [Verified, fetched]
- Material 3 Expressive (announced 2025-05-13) adds "more natural, springy animations", shape morphing and emphasised type ([Google blog, 2025-05-13](https://blog.google/products/android/material-3-expressive-android-wearos-launch)). Google said it was its most-researched update, with 46 studies and more than 18,000 participants ([Dezeen, 2025-05-28](https://dezeen.com/2025/05/28/google-ushers-in-age-of-expressive-interfaces-with-material-design-update/)). [Company-reported, Secondary] Expressive replaces fixed durations with spring tokens: spatial and effects, each fast, default or slow. Commonly reported M3 easings are `standard = cubic-bezier(0.2, 0, 0, 1)` and `emphasized-decelerate = cubic-bezier(0.05, 0.7, 0.1, 1)` ([Flutter `MaterialSpringMotion`](https://pub.dev/documentation/flutter_floating_bottom_bar/latest/flutter_floating_bottom_bar/MaterialSpringMotion-class.html); [Secondary], confirm on m3.material.io).
- Reduced motion: Android has no dedicated flag. "Remove animations" sets `Settings.Global.ANIMATOR_DURATION_SCALE` to 0, and Compose respects it ([dev.to, Eeva-Jonna Panula](https://dev.to/eevajonnapanula/android-animations-and-reduced-motion-2em2)). [Secondary] On iOS, read `UIAccessibility.isReduceMotionEnabled` or SwiftUI `accessibilityReduceMotion`. This is standard API, but I did not fetch its doc page in this session.

### Recommendation

- **Meaningful motion only:** screen transitions (native), the amount keypad digit entry (subtle, under 120 ms), a state change on the payment status screen (pending to success morph), and pull-to-refresh.
- **No motion on:** balance numbers counting up (it delays the one number users came for), list rows, or the tab bar.
- **Reduce Motion:** replace movement with cross-fades and keep haptics and text. The success screen must be fully understandable as a static image.
- Use the platform spring and easing defaults. Token the *durations* only for custom work (§12).

---

## 8. Haptics

- Apple offers notification (success, warning, error), impact and selection feedback. Standard controls already play haptics. "Don't overuse feedback" ([Apple HIG Playing haptics](https://developer.apple.com/design/human-interface-guidelines/playing-haptics)). [Secondary, from search snippets of the official page]
- Android: "less is more". Prefer clear haptics over buzzy ones and use predefined `HapticFeedbackConstants`. `CONFIRM` and `REJECT` arrived in API 30 and need no VIBRATE permission when called through a View ([Android haptics principles](https://developer.android.com/develop/ui/views/haptics/haptics-principles); [HapticFeedbackConstants](https://developer.android.com/reference/android/view/HapticFeedbackConstants.html)).

**Recommendation.** Haptics map to terminal outcomes only.

| Event | iOS | Android |
|---|---|---|
| `SUCCEEDED` | `.success` | `CONFIRM` |
| `FAILED` | `.error` | `REJECT` |
| PIN wrong, validation error | `.error` | `REJECT` |
| Entering `AWAITING_CONFIRMATION` | `.warning` (once) | none (no neutral "warning" constant; do not use `CONFIRM`) |
| Keypad digit | `.selection` or none | `KEYBOARD_TAP` or none |

Never fire a success haptic before the backend reports `SUCCEEDED`.

---

## 9. Empty states, loading and success moments

- **Loading:** under 1 s needs no indicator. From 1 to 10 s, use a skeleton or spinner. Spinners suit a single module. Over 10 s needs explicit progress or an estimate ([NN/g, Skeleton screens](https://nngroup.com/articles/skeleton-screens/)). [Secondary] Evidence on skeletons is mixed: a 2017 Viget test found skeletons felt *slowest* ([Viget](https://viget.com/articles/a-bone-to-pick-with-skeleton-screens)).
  - **Recommendation:** skeletons for the transaction list and home cards. **Never a skeleton or shimmer on the balance figure.** Show the last known balance with an "Updated 2 min ago" label instead. Money that visibly "loads" feels unstable. A payment awaiting a PSP outcome gets a dedicated status screen (pending illustration, plain-language copy, "We'll notify you") and never an endless spinner.
- **Empty states:** each needs a one-line explanation, one primary action ("Add money"), and the small spot illustration. For a new user, the empty transaction list should explain how to fund the wallet.
- **Success moments:** confirm money movement without making it a game.
  - The success screen shows a large check, the exact amount, the recipient's verified name, the reference and the time in WAT (AGENTS.md rule 10). Buttons: "Share receipt" and "Done".
  - One short (under 600 ms) check-mark draw and a success haptic. No confetti on transfers. Save heavier celebration for user milestones that aren't transactions (first savings goal met, KYC tier upgraded), and even then keep it subtle.
  - Never show success for `AWAITING_CONFIRMATION`.

---

## 10. Receipt design (shareable image receipts)

Context: fake receipts and screenshots are a widespread fraud in Nigeria. The common advice is "check your balance, not the receipt" ([ThisDay, 2025-06-28](https://www.thisdaylive.com/2025/06/28/how-not-to-fall-prey-to-fake-bank-alerts); [Legit.ng](https://www.legit.ng/business-economy/money/1579971-how-spot-fake-bank-alerts-nigerians-face-growing-dangers-fraud)). Some outlets advise comparing the account name on the receipt with the registered name ([Legit.ng](https://www.legit.ng/business-economy/money/1579971-how-spot-fake-bank-alerts-nigerians-face-growing-dangers-fraud)). [Secondary]

**Recommendation:**

- **Fixed layout, rendered on the device from server data.** Show the brand mark, status (text, icon and colour), amount (hero, tabular, with kobo), sender name (masked as needed), recipient name and bank, masked account (`••4821`), narration, date and time in WAT, transaction reference, session ID or PSP reference where applicable, and fee.
- **Verification affordance:** a QR code or short URL to a verify page that shows only status, amount and masked parties for that reference. Add the line "Verify this receipt in the app or at <domain>/verify". This is a product and security decision (§15) with privacy implications. Expose no full names or account numbers on a public page.
- **Formats:** PNG for chat apps such as WhatsApp, and PDF for records. Set receipts on a light background whatever the app theme, so they print and forward well. Use a fixed size of 1080 px wide. Don't let Dynamic Type reflow the image.
- **Status honesty:** receipts can only be generated for `SUCCEEDED` and `REVERSED`. Anything else produces a "Transaction status" sheet clearly labelled **"Not a receipt: payment pending"** with a pending watermark.
- **Anti-forgery cues that are cheap for us and costly for forgers:** a server-issued reference, QR verify, and a subtle tokenised pattern. None of these replace verification. They only make it easy.

---

## 11. Platform-native look vs custom brand

### Evidence

- iOS 26 introduced Liquid Glass, a material for the *controls and navigation layer*. Standard components adopt it automatically. Apple says: "Don't use Liquid Glass in the content layer", "Use Liquid Glass effects sparingly", and use the clear variant only over rich media ([Apple HIG Materials, updated 2025-09-09](https://developer.apple.com/design/human-interface-guidelines/materials); [Apple Newsroom, 2025-06](https://www.apple.com/newsroom/2025/06/apple-introduces-a-delightful-and-elegant-new-software-design/)). [Verified, fetched]
- Legibility complaints led Apple to add a Clear/Tinted Liquid Glass setting in iOS 26.1 ([9to5Mac, 2025-10-21](https://9to5mac.com/2025/10/21/ios-26-1s-new-liquid-glass-setting-is-a-win-for-apple-and-users-alike/); [TidBITS, 2025-10-21](https://tidbits.com/2025/10/21/ios-26-1-to-add-optional-opacity-to-liquid-glass/)).
- Monzo built its own Compose component library because its design system "started to deviate from Material Design" ([Android Developers case study](https://developer.android.com/stories/apps/monzo-compose)). [Secondary]
- Material 3 Expressive is rolling out across Android 16 and Google apps ([Google blog, 2025-05-13](https://blog.google/products/android/material-3-expressive-android-wearos-launch)).

### Trade-off for a 3-engineer team

| Approach | Pros | Cons |
|---|---|---|
| Fully native (SwiftUI + Compose, system components) | Free accessibility, Dynamic Type, Liquid Glass and M3E updates; least code | Two codebases; brand expressed mostly through colour, type and illustration |
| Cross-platform (Flutter / React Native) with custom design | One codebase; identical brand | Must hand-build platform behaviour (haptics, Dynamic Type, keyboard, Liquid Glass approximations); more design debt |
| Hybrid: native chrome plus branded content layer | Feels at home on each OS; brand lives where users look (amounts, cards, receipts) | Still requires discipline about which layer is which |

**Recommendation:** the hybrid approach, whatever the framework. Leave tab bars, navigation bars, sheets, alerts, pickers and the keyboard native or native-looking. Put the brand into the content layer: balance card, amount hero, transaction rows, status screens and receipts. Don't fake glass in content. The framework choice is an engineering decision covered elsewhere. It is listed in §15 because it decides how much of this is free.

---

## 12. Design tokens and a minimal v1 component set

### Standards and tooling

- The **DTCG Format Module 2025.10** is the first stable version (2025-10-28). It is a W3C *Community Group* report, not a W3C Standard ([W3C DTCG announcement](https://w3.org/community/design-tokens/2025/10/28/design-tokens-specification-reaches-first-stable-version/); [Format 2025.10](https://www.designtokens.org/tr/2025.10/)).
- **Style Dictionary v4+ reads DTCG** (`$value`/`$type`), but formats can't be mixed in one instance. Reports say v5 targets DTCG 2025.10 ([Style Dictionary changelog](https://github.com/amzn/style-dictionary/blob/main/CHANGELOG.md); [Tokens Studio DTCG docs](https://docs.tokens.studio/convert-to-dtcg-format)). [Secondary on v5 details] It outputs Swift, Kotlin/Compose, Android XML and CSS.

### Starter token set (proposal; all contrast ratios [Verified] with WCAG 2.x relative-luminance formula)

**Colour, light and dark** (brand hue is a placeholder pending §15)

| Token | Light | Dark | Use | Check |
|---|---|---|---|---|
| `color.bg.default` | `#FFFFFF` | `#0B0D10` | App background | — |
| `color.bg.sunken` | `#F4F5F7` | `#000000`* | Grouped background | *Alternatively `#0B0D10`. Decide in design review |
| `color.surface.raised` | `#FFFFFF` + shadow | `#1A1E24` | Cards, sheets | — |
| `color.text.primary` | `#111418` | `#F3F4F6` | Body, amounts | 18.47 / 17.68 : 1 |
| `color.text.secondary` | `#5B6370` | `#A3AAB5` | Labels, metadata | 6.06 / 8.32 : 1 |
| `color.text.tertiary` | `#6E7581` | — | Timestamps (still AA) | 4.64 : 1 |
| `color.border.strong` | `#8A919C` | `#5E6672` | Input outlines, focus | 3.18 / 3.35 : 1 (non-text) |
| `color.border.subtle` | `#E3E5E8` | `#2A2F37` | Dividers (decorative) | n/a |
| `color.brand.accent` | `#F5B700` | `#F5B700` | Primary button fill, brand moments. **Never text on light** | Ink on accent 10.25 : 1. Accent on white 1.80 : 1 (FAIL) |
| `color.brand.onAccent` | `#111418` | `#111418` | Text and icons on accent | 10.25 : 1 |
| `color.money.in` | `#0E7A3D` | `#4CC27E` | Inflow amounts, success | 5.43 / 8.64 : 1 |
| `color.status.pending` | `#9A5B00` | `#F2B544` | PENDING / AWAITING | 5.43 / 10.63 : 1 |
| `color.status.danger` | `#C2261D` | `#FF6B60` | FAILED, errors | 5.85 / 6.97 : 1 |
| `color.status.info` | `#1F5FCC` | `#6FA3FF` | REVERSED, links, info | 5.89 / 7.74 : 1 |
| `color.status.*.container` | success `#E6F4EC`, danger `#FDECEA`, pending `#FFF4E0` | ~12% tint of dark hue on `#1A1E24` (to define) | Badge and banner backgrounds | Status text on container: 4.78 / 5.12 / 4.98 : 1 |

Increased-contrast variants (iOS requirement) still need defining: darken light-mode status hues by about one step and lighten dark-mode ones. Tracked in §15.

**Type scale** (iOS points / Android sp; maps to Apple text styles at default size)

| Token | Size / line height | Weight | Maps to | Notes |
|---|---|---|---|---|
| `type.amount.hero` | 40 / 48 | 600 | Large Title+ | `tnum`; scales with Dynamic Type, capped and wrapped at AX sizes |
| `type.amount.large` | 28 / 34 | 600 | Title 1 | `tnum` |
| `type.title` | 22 / 28 | 600 | Title 2 | Screen titles |
| `type.headline` | 17 / 22 | 600 | Headline | Row titles, list amounts (`tnum`) |
| `type.body` | 17 / 22 | 400 | Body | Apple default body size is 17 pt |
| `type.callout` | 16 / 21 | 400 | Callout | Form inputs |
| `type.subhead` | 15 / 20 | 400 | Subheadline | Secondary lines |
| `type.footnote` | 13 / 18 | 400 | Footnote | Timestamps, references |
| `type.caption` | 12 / 16 | 500 | Caption 1 | Badges. Above the 11 pt minimum |

Weights: never below 400 (Apple advises against light weights).

**Spacing** (4-pt base): `space.0=0, 1=4, 2=8, 3=12, 4=16, 5=20, 6=24, 8=32, 10=40, 12=48, 16=64`. Screen gutter = 16 (20 on larger phones). Row vertical padding = 12. Minimum touch target 44 pt (iOS) or 48 dp (Android).

**Radii:** `radius.sm=8` (inputs, badges), `radius.md=12` (buttons, rows), `radius.lg=20` (cards, balance card), `radius.xl=28` (bottom sheets top corners), `radius.full=9999` (pills, avatars). Note: iOS 26 / Liquid Glass leans to capsule and concentric shapes. If buttons are capsule-shaped (`radius.full`) they sit better beside native controls. Decide at the design review.

**Elevation** (light mode uses shadow; dark mode uses surface lightness, not shadow)

| Token | Light | Dark |
|---|---|---|
| `elevation.0` | none | `#0B0D10` |
| `elevation.1` (cards) | `0 1 2 rgba(17,20,24,.06), 0 1 3 rgba(17,20,24,.10)` | `#1A1E24` |
| `elevation.2` (sheets, sticky CTA) | `0 4 12 rgba(17,20,24,.12)` | `#22272E` |
| `elevation.3` (modals) | `0 12 32 rgba(17,20,24,.18)` | `#2A3038` |

**Motion** (custom animations only; system transitions keep platform defaults)

| Token | Value | Use |
|---|---|---|
| `motion.duration.instant` | 0 ms | Reduced-motion substitute |
| `motion.duration.fast` | 120 ms | Keypad digit, toggle, press state |
| `motion.duration.base` | 200 ms | Cross-fades, badge state change |
| `motion.duration.slow` | 320 ms | Sheet content, status morph |
| `motion.duration.success` | 600 ms max | Check-mark draw (one-off) |
| `motion.easing.standard` | `cubic-bezier(0.2, 0, 0, 1)` | Reported M3 standard. [Secondary] |
| `motion.easing.emphasized` | `cubic-bezier(0.05, 0.7, 0.1, 1)` | Entering elements. [Secondary] |
| `motion.spring` | platform default (`.smooth` / M3 spatial default) | Prefer springs where native |

These durations are my proposal, informed by Apple's "brief and precise" guidance. They are not copied from a published spec.

### Minimal v1 component set (about 18)

Foundations: `Text` (type tokens), `Icon`, `Amount` (formatter, sign, `tnum`, hide/reveal), `Avatar` (initials fallback).
Actions: `Button` (primary/secondary/tertiary/destructive, loading state), `IconButton`.
Inputs: `TextField`, `AmountInput` + `NumericKeypad`, `PinInput` (masked), `SearchField`.
Display: `ListRow` (leading avatar/icon, title, subtitle, trailing amount/status), `TransactionRow` (specialisation), `StatusBadge` (6 payment states), `BalanceCard`, `Banner` (info/warn/error), `EmptyState`, `Skeleton`.
Containers: `Sheet` (bottom sheet, native where possible), `StatusScreen` (success/pending/failed/reversed), `ReceiptView` (renders to image/PDF).

---

## 13. Tools and workflow without a full-time designer

**Recommendation (lowest-overhead path):**

1. **Start from official kits, not Dribbble shots.** Use Apple's iOS 26 UI kit for Figma (updated for Liquid Glass; Apple has since posted iOS 27 kits) ([iClarified](https://www.iclarified.com/97928/apple-releases-ios-26-and-ipados-26-ui-kit-for-figma); [Apple Developer News](https://developer.apple.com/news?id=e2lxw9l1)). Use Google's Material 3 Design Kit, listed in Figma's built-in kits ([Figma help](https://help.figma.com/hc/en-us/articles/24037724065943)). [Secondary on the Material kit's current version]
2. **Keep one Figma file** with variables for the tokens in §12 and the ~18 components. Draw only the screens that matter: home, send flow, status screens, receipt, history, KYC.
3. **Make the token JSON (DTCG) the source of truth and keep it in git.** Either export from Figma via Tokens Studio, or hand-edit the JSON and import it into Figma. Run Style Dictionary in CI to generate `Tokens.swift` and `Tokens.kt`. Lint for contrast in CI by reusing the ratio check from this research.
4. **Buy design time in bursts:** (a) a 2 to 4 week brand sprint with a freelance or agency designer for logo, accent hue, ₦ treatment and illustration style; (b) a quarterly half-day UI review. That is cheaper than a hire and avoids "engineer-designed" drift.
5. **Write things down like Paystack does.** Keep 5 to 7 design principles in the repo (e.g., "Status is never ambiguous"), so three engineers make the same call without a designer in the room ([Paystack design principles, Aug 2023](https://paystack.com/blog/engineering-design/design-principles), [Secondary]).
6. **Write copy with the same care.** Monzo publishes its in-app writing system as a Figma file ([Monzo blog](https://monzo.com/blog/weve-made-our-writing-system-available-to-all)). It's a useful template for status copy.
7. **Test accessibility:** run the iOS Accessibility Inspector and Android Accessibility Scanner on each release. Check every screen at the largest Dynamic Type and font-scale setting, and with a colour-blindness simulator (Figma plugin or device setting).

---

## 14. Gaps and uncertainty

- I could not open Wise, Revolut, Moniepoint, Paystack-blog, Creative Review, Fast Company or Medium pages (HTTP 403). Brand details for those are second-hand.
- I found no official published token values for Wise, Monzo, Cash App, Mercury or Revolut. Hex values circulating on "DESIGN.md" sites are reverse-engineered and are deliberately not used here.
- I found no Nigeria-specific research on colour and trust perception, or on colour-vision deficiency prevalence. User testing with Nigerian users (including older users and users on low-end Android with small, dim screens) is the real validation step.
- I did not verify that SF Pro contains ₦ by parsing it. It renders on iOS, but confirm in the device QA checklist.
- M3 easing and duration values come from third-party implementations. Confirm on m3.material.io before hard-coding.

---

## 15. Open decisions for the product owner

1. **Brand accent hue.** Marigold on ink (starter), terracotta or clay, deep teal, or other? Purple and mid-green are excluded unless you choose to accept the clash. Who owns the brand sprint, and what's the budget?
2. **Typeface.** System fonts (free, safest), Inter or Plus Jakarta Sans (one cross-platform voice, both verified for ₦ and `tnum`), or a commissioned custom face or ₦ glyph later?
3. **Framework.** Native (SwiftUI + Compose) or cross-platform? This decides how much platform behaviour (Liquid Glass, Dynamic Type, haptics) comes free.
4. **Outflow colour.** Do you accept neutral (not red) outgoing amounts? It is the recommendation, but it goes against a common convention.
5. **Receipt verification.** Should there be a public verify page or QR? What data may it show (privacy and NDPA review)? Which domain?
6. **Dark mode at launch.** Recommended yes. Confirm that it is in v1 scope for QA.
7. **Celebration policy.** Allow any celebratory moments (milestones) beyond the plain transfer-success check? Where is the line?
8. **Balance privacy default.** Is the balance hidden or shown when the app opens?
9. **Android dynamic colour.** Allow wallpaper-based tinting of chrome, or keep a fixed brand look?
10. **Design capacity.** Freelance bursts (recommended) or a part-time or contract designer for the first 6 months?
11. **Illustration.** Commission a small bespoke set (recommended), or ship v1 with icons only?
12. **Copy language.** English only for v1, or Nigerian Pidgin, Hausa, Yoruba or Igbo later? This affects type choice: check diacritic coverage for Yoruba and Igbo before committing to a font.

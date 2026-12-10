# Apple and Emil design craft

## Invariant

[DESIGN.md](../../../DESIGN.md) remains the single authority for every shared visual token across the web and native Gio clients. Every shared scale token MUST preserve exact bijection across [DESIGN.md](../../../DESIGN.md#scale), [scale.ts](../../../web/src/lib/theme/scale.ts), [theme.ts](../../../web/src/lib/theme/theme.ts) CSS output, [native-design.md](../../dalgona/spec/native-design.md#v05-native-token-bindings), and [scale.go](../../../internal/dalgona/gui/theme/scale.go).

- Optical typography tracking scales by role in `em` units (`trackingDisplay` `-0.022em`, `trackingTitle` `-0.015em`, `trackingBody` `-0.005em`, `trackingCaption` `0.01em`). Each maps one-to-one to a unitless `float32` multiplier of the active font size in Go (`TrackingDisplay`, `TrackingTitle`, `TrackingBody`, `TrackingCaption`).
- Custom easing curves replace built-in defaults. `easeOutCurve` (`cubic-bezier(0.22, 1, 0.36, 1)`) handles discrete entrances and press interactions, and `easeInOutCurve` (`cubic-bezier(0.65, 0, 0.35, 1)`) handles on-screen state morphs. Go maps each curve to four unitless `float32` constants (`X1`, `Y1`, `X2`, `Y2`). `ease` (`ease-out`) stays for baseline colour and border transitions.
- Tactile feedback and materialization keep discrete bounds. `pressScale` (`0.97` over `motionQuick` `120ms`) applies only to discrete action buttons and never to high-frequency list rows or disabled controls. `motionEnter` (`180ms`) and `@starting-style` `enterScale` (`0.96`) apply only to discrete modals and dialogs. They are forbidden on `/` or `@` autocompletes, keyboard-initiated actions, and high-frequency list rows.
- Translucent chrome (`chromeOpacity` `0.95` over `surface`, `chromeBlur` `16px` under the 20 px compositor budget, `scrimOpacity` `0.8` over `canvas`) MUST preserve WCAG 2.2 AA contrast. Contrast MUST stay at least `4.5:1` for all text roles and `3:1` for `strong` boundaries across all four concrete themes (`night`, `soft-night`, `day`, `soft-day`), including alpha-compositing over worst-case underlying palette colours.
- Accessibility media fallbacks remain mandatory. `@media (prefers-reduced-motion: reduce)` resets `--motion-breath`, `--motion-quick`, and `--motion-enter` to `0s`, and resets `--press-scale` and `--enter-scale` to `1`. `@media (prefers-reduced-transparency: reduce)` resets `--chrome-opacity:1`, `--chrome-blur:0px`, and `--scrim-opacity:1`. `@media (prefers-contrast: more)` promotes `--line` and `--strong` to `--text` (matching Go `Name.WithHighContrast()`) and forces opaque chrome. `@media (forced-colors: active)` forces opaque chrome while preserving system colour borders (`ButtonText`, `CanvasText`, `Highlight`) and visible focus rings.
- Existing contracts remain intact: the `anchor` edit default, the four palette tables (`night`, `soft-night`, `day`, `soft-day`), FNV-1a thread-hue assignment, the `StateTag` `breathe` animation (`1.8s`, `0.4` floor), and all four terminal stability rules in [DESIGN.md](../../../DESIGN.md#principles).
- `internal/dalgona/gui/theme/scale.go` MUST expose pure Go constants (`float32` ratios, `time.Duration`, `Dp`, `Sp`) with zero `gioui.org` imports and zero wrapper types.

## Scope

This decision applies to [DESIGN.md](../../../DESIGN.md), [native-design.md](../../dalgona/spec/native-design.md), `web/src/lib/theme/`, and `internal/dalgona/gui/theme/`, and governs all downstream web and native desktop UI components.

Primary references:

- Apple Human Interface Guidelines (Layout, Motion, Materials, Typography) and WWDC *Designing Fluid Interfaces* and *The Details of UI Typography* for optical size-specific tracking, interruptible curves, and translucent material hierarchy.
- Emil Kowalski UI motion engineering for custom `ease-out` / `ease-in-out` cubic-bezier curves, `< 300ms` control response, `:active` `scale(0.97)`, non-zero `scale(0.96)` `@starting-style` entrance, zero animation on keyboard-initiated high-frequency actions, and `< 20px` backdrop blur.
- W3C WCAG 2.2 Level AA (1.4.3 Contrast Minimum `>= 4.5:1`, 1.4.11 Non-text Contrast `>= 3:1`, 2.5.8 Target Size Minimum `24x24 CSS px`).
- MDN CSS specifications for `@starting-style`, `prefers-reduced-motion`, `prefers-reduced-transparency`, `prefers-contrast`, and `forced-colors`.

## Enforcement

- [design-contract.test.ts](../../../web/src/lib/theme/design-contract.test.ts) checks bijection across `DESIGN.md`, `scale.ts`, and `tokenCss()` output, including signed negative tracking values and `cubic-bezier(...)` curves. It also verifies `@media` resets for `prefers-reduced-motion`, `prefers-reduced-transparency`, `prefers-contrast`, and `forced-colors`, plus WCAG AA `>= 4.5:1` text and `>= 3:1` boundary contrast across all four themes with translucent `chromeOpacity` compositing.
- [theme_test.go](../../../internal/dalgona/gui/theme/theme_test.go) parses `DESIGN.md`, `web/src/lib/theme/scale.ts`, `docs/dalgona/spec/native-design.md`, and the `scale.go` AST to enforce Go constant bijection, V05 native-only parity, token ordering invariants, and translucent/high-contrast WCAG ratios.
- The `design-tokens` depguard rule in [.golangci.yml](../../../.golangci.yml) rejects any `gioui.org` import inside `internal/dalgona/gui/theme/**`.
- `just fmt-check`, `just docs-links`, `just spec-style`, `pnpm -C web exec biome ci`, `pnpm -C web exec svelte-check`, and `internal/commentgate` verify formatting, link integrity, specification style, and zero-comment compliance.

## Rejected alternatives

- Uniform `letter-spacing` across all typographic roles. It lost because display headings spread apart without negative tracking (`-0.022em`) while small captions crowd together without positive tracking (`0.01em`).
- Built-in CSS `ease-in` or `scale(0)` modal entrances. They lost because `ease-in` delays initial movement and `scale(0)` pops from nothing instead of materializing smoothly from `0.96`.
- Animating `/` or `@` autocompletes and high-frequency list rows. It lost because repeated keyboard-driven interactions become perceptibly slower with entrance delays or press scaling.
- Chrome opacity of `0.85` over `surface`. It lost because alpha-compositing `soft-night` `surface` over scrolled `text` (`#CECDC3`) at `0.85` drops `dim` text contrast to `3.72:1`, below WCAG AA `4.5:1`. An opacity of `0.95` keeps at least `4.75:1` for every text role and `3.04:1` for `strong` boundaries.
- Backdrop blur radii above `20px` (such as `24px` or `32px`). They lost because large Gaussian blur kernels sharply increase GPU and software compositor cost in Safari and on low-power devices.
- Go wrapper structs, methods, or `gioui.org` unit types in `internal/dalgona/gui/theme/scale.go`. They lost because `design-tokens` keeps `theme` free of `gioui.org` so headless tests run on pure Go constants without wrapper indirection.

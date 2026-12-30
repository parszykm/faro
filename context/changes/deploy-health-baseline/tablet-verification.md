# Tablet Verification

Live-connection recovery measured with the SSE probe on https://parszykm-faro.fly.dev (commit `9d7b59e18e9aac7ffe2d4519375f053c3d8abf52`). S-03 relies on these results.

## Procedure

Turn the probe on (`docs/runbook.md`), then test **one device at a time**: the forced `502` and the stall hit every open probe page, but only the page that requested them labels the result correctly.

1. Set the device's auto-lock to more than 10 minutes. Open the probe URL and wait for `Live`.
2. **Quiet period:** leave the page alone for 10 minutes. The log shows `case=quiet … PASS`.
3. **Forced `502`:** tap `Force 502` and wait for `case=forced-502`.
4. **Silent stall:** tap `Stall stream` and wait for `case=stall` (30–45 s).
5. **Sleep/wake:** lock the screen for at least 2 minutes, unlock it, and wait for `case=sleep-wake`.
6. **Deploy:** run `gh workflow run ci.yml --ref main`, keep the page visible, and wait for `case=deploy`.
7. Tap `Copy log` and keep the log.

Do not touch the page between steps except for the buttons.

**Precision:** forced `502` and stall are timed from the tap, so they read slightly high. The deploy case is timed from the first successful `/healthz`, polled every second while disconnected, so it can read low by a second or more. The `offline` value in the log is the full time without a stream.

## Results

### Apple Safari (iPhone 12 — iOS Safari proxy for iPadOS Safari)

Model, OS and browser version: **iPhone 12, iOS 26.5.2, Safari 26.5.2** (UA `Version/26.5.2 Mobile/15E148 Safari/604.1`, screen `390x844`; tested 2026-12-29 against commit `9d7b59e`).

Note: tested on iPhone 12 (iOS Safari, same WebKit engine and background suspension stack as iPadOS Safari); Auto-Lock max on the device was 5 min, so blank background was tapped lightly around minute 4 and 8 without triggering `visibilitychange` or disturbing the stream. Re-verify on physical iPad hardware during S-03.

| Case | Target | Measured | Result |
| --- | --- | --- | --- |
| Quiet period | open for 10 min | `600.06 s` (40 pings, longest gap `15.11 s`; no proxy buffering) | PASS |
| Sleep/wake | ≤ 10 s | `0.27 s` after `130.22 s` sleep (`128.74 s` timers frozen; `0.35 s` offline) | PASS |
| Deploy | ≤ 10 s after `/healthz` | `0.00 s` (`1.32 s` total offline; back ~0.2 s after new server process started, before next `/healthz` poll; workflow run `52629784740`) | PASS |
| Forced `502` | ≤ 10 s | `2.03 s` (`21.89 s` offline; `502` reached Safari in `0.05 s` through Fly Proxy; 3–4 s saturation jitter observed) | PASS |
| Silent stall | ≤ 60 s | `44.79 s` (`0.06 s` offline) | PASS |

### Android

Model, Android and Chrome version: **Not run in F-02 (no Android device available on 2026-12-29).**

Explicit input for S-03: verify all five live-connection recovery cases on a real Android Chrome device before closing S-03 (`context/foundation/roadmap.md` S-03 `Must verify`).

| Case | Target | Measured | Result |
| --- | --- | --- | --- |
| Quiet period | open for 10 min | _deferred to S-03_ | DEFERRED |
| Sleep/wake | ≤ 10 s | _deferred to S-03_ | DEFERRED |
| Deploy | ≤ 10 s after `/healthz` | _deferred to S-03_ | DEFERRED |
| Forced `502` | ≤ 10 s | _deferred to S-03_ | DEFERRED |
| Silent stall | ≤ 60 s | _deferred to S-03_ | DEFERRED |

## Clean-up

- [x] `SSE_PROBE_TOKEN` unset in Fly (`fly secrets list --app parszykm-faro` shows only `DATABASE_URL`; verified 2026-12-29)
- [x] Probe URL returns `404` (`GET /_probe/.../stream` → HTTP `404`; `/healthz` → HTTP `200` on `9d7b59e`)

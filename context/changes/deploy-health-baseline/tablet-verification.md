# Tablet Verification

Live-connection recovery measured with the SSE probe on https://parszykm-faro.fly.dev. S-03 relies on these results.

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

### iPad

Model, iPadOS and Safari version: _pending_

| Case | Target | Measured | Result |
| --- | --- | --- | --- |
| Quiet period | open for 10 min | _pending_ | |
| Sleep/wake | ≤ 10 s | _pending_ | |
| Deploy | ≤ 10 s after `/healthz` | _pending_ | |
| Forced `502` | ≤ 10 s | _pending_ | |
| Silent stall | ≤ 60 s | _pending_ | |

### Android

Model, Android and Chrome version: _pending_

| Case | Target | Measured | Result |
| --- | --- | --- | --- |
| Quiet period | open for 10 min | _pending_ | |
| Sleep/wake | ≤ 10 s | _pending_ | |
| Deploy | ≤ 10 s after `/healthz` | _pending_ | |
| Forced `502` | ≤ 10 s | _pending_ | |
| Silent stall | ≤ 60 s | _pending_ | |

## Clean-up

- [ ] `SSE_PROBE_TOKEN` unset in Fly
- [ ] Probe URL returns `404`

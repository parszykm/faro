# Tablet Verification

Live bar screen on real tablets, against https://parszykm-faro.fly.dev. Status: **not run yet**. Fill in the `_pending_` fields.

Deployed commit (`/healthz`): _pending_ · Tested on: _pending_

## Setup

1. Use a dedicated test owner and venue. Never use a real restaurant: the test deletes calls.
2. Register 10 lamps with `faro lamp create --count 10` (`docs/runbook.md`).
3. Run `make sim FARO_TARGET=https://parszykm-faro.fly.dev` and paste the output. Before pairing, do the `403` check below. Then pair all 10 lamps.
4. Pair each tablet from **Bar Tablet Access**. Set its auto-lock to more than 10 minutes, or as long as it allows.

## Recovery

Time each case with a stopwatch or a screen recording, from the event to the `Live` pill with a correct queue. Press a lamp after each recovery: it must appear.

- **Quiet period:** leave `/bar` open for 10 minutes without touching it, then press a lamp.
- **Sleep/wake:** lock the tablet for at least 2 minutes, press a lamp, then unlock.
- **Wi-Fi drop:** turn Wi-Fi off for 30 s, press a lamp, then turn it on. Time from the moment Wi-Fi is connected.
- **Deploy:** run `gh workflow run ci.yml --ref main`. Time from the first successful `/healthz` after the restart.
- **Revoke:** press `Revoke` for this tablet in the Owner Console.

The F-02 probe is gone, so a forced `502` and a silent stall cannot be triggered on their own. A deploy covers the `502`; the 45 s stall watchdog is covered by `web/src/realtime/useVenueStream.test.ts`.

### Android Chrome

Model, Android and Chrome version: _pending_

| Case | Target | Measured | Result |
| --- | --- | --- | --- |
| Quiet period | `Live` after 10 min, press appears | _pending_ | _pending_ |
| Sleep/wake | ≤ 10 s | _pending_ | _pending_ |
| Wi-Fi drop | ≤ 10 s | _pending_ | _pending_ |
| Deploy | ≤ 10 s after `/healthz` | _pending_ | _pending_ |
| Revoke | pairing screen immediately | _pending_ | _pending_ |

### iPadOS Safari (physical iPad)

Model, iPadOS and Safari version: _pending_

| Case | Target | Measured | Result |
| --- | --- | --- | --- |
| Quiet period | `Live` after 10 min, press appears | _pending_ | _pending_ |
| Sleep/wake | ≤ 10 s | _pending_ | _pending_ |
| Wi-Fi drop | ≤ 10 s | _pending_ | _pending_ |
| Deploy | ≤ 10 s after `/healthz` | _pending_ | _pending_ |
| Revoke | pairing screen immediately | _pending_ | _pending_ |

## Queue behaviour

| Check | Expected | Result |
| --- | --- | --- |
| Press an unpaired lamp | `403`, nothing on `/bar` | _pending_ |
| Press an unknown lamp | `401`, nothing on `/bar` | _pending_ |
| Press lamps 3, 1, 2 | Rows in the order 3, 1, 2 | _pending_ |
| Press a waiting lamp again, and `Burst x5` | No new row, timer not reset | _pending_ |
| Press all 10 lamps quickly from one network | Ten `202`, no `429` | _pending_ |

## Press-to-screen latency

Film the simulator and the tablet in one video. Measure from the button press to the row appearing. The `ms` value in the simulator is only the HTTP round trip and does not replace this. Record which tablet was filmed.

Never merge the two samples.

### Warm database

At least 40 new calls: 10 lamps × 4 rounds. Clear the test venue between rounds with the SQL in `docs/runbook.md` and reload `/bar`. Target: p95 < 2 s. With 40 values, p95 is the 38th when sorted from fastest to slowest.

| Calls | Median | p95 | Max | Result |
| --- | --- | --- | --- | --- |
| _pending_ | _pending_ | _pending_ | _pending_ | _pending_ |

### Cold database

At least 5 new calls, each after more than 5 minutes without database activity: keep `/app` and `/readyz` closed, and do not reload `/bar`. A known limit with no pass or fail threshold.

| Call | Idle before | Latency |
| --- | --- | --- |
| 1 | _pending_ | _pending_ |
| 2 | _pending_ | _pending_ |
| 3 | _pending_ | _pending_ |
| 4 | _pending_ | _pending_ |
| 5 | _pending_ | _pending_ |

## Open items

- [ ] **Always-warm database.** Neon Free suspends after 5 idle minutes, so the first call after a quiet spell can miss the 2 s target. Decide whether to pay for a database that stays awake **before the first real venue goes live**.

## Clean-up

- [ ] Test calls deleted
- [ ] Simulator cleared (`Clear all`)
- [ ] Tablets revoked in the test venue

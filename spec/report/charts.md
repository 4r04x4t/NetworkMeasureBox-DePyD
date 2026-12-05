# Report charts (R-03a)

The five charts of the dossier: latency, loss, jitter, speed, and compliance. The Go code is
`internal/report/chart`, and the brief is `docs/briefs/R-03.md` 4.7.

## Geometry

- `viewBox="0 0 800 380"`. The plot area is x 64..736 and y 24..324.
- Coordinates are integers in tenths of a unit, written with one decimal. There is no floating
  point, so every architecture writes the same bytes.
- `x10 = 640 + (t - start) * 6720 / (end - start)`. The time is clamped to the window, and
  `end > start` (an empty window gives the empty chart).
- `y10 = 240 + 3000 - v * 3000 / ymax`.
  - `ymax = nice(max(values, contract speeds))`: the next value of the form
    1, 2, 2.5 or 5 x 10^k that is at or above it.
  - Each unit has a floor for `ymax`: 1 ms (1000 µs), 1 Mbit/s, or 1 % (10 permille).
  - The compliance chart's top is fixed at 150 %.

## Columns

- The window is split into columns of `ceil(minutes / 672)` whole minutes each.
- A column takes the minute rows of the line targets. Rows are left out when they belong to the
  gateway or a disabled target, lie inside an own window, have `sent < 1` or `sent > 2^20`, have
  `lost` outside `0..sent`, or have a value outside `0..2^32` µs.
- A column with no rows is a **gap**. When an own window covers it entirely, it is an **own**
  gap.
- `answered = sent - lost`. The values of a column:

| Value | Formula | Absent when |
| :--- | :--- | :--- |
| Loss (permille) | `Σlost * 1000 / Σsent` (floor division) | never, outside a gap |
| RTT | `Σ(rtt_avg * answered) / Σanswered`, over the rows with `rtt_avg` set | `Σanswered = 0` |
| Band | minimum of `rtt_min`, maximum of `rtt_max` | neither is set |
| Jitter | `Σ(jitter * (answered - 1)) / Σ(answered - 1)`, over the rows with jitter set and `answered >= 2` | that weight sum is 0 |

### Vectors (`TestColumnVectors`)

- **V1:** 3 targets, each with 60/60 lost → loss 1000 permille; no RTT, band or jitter.
- **V2:** 60/59 lost, RTT 20000 µs → loss 983 permille, RTT 20000 µs, band 20000..20000, no jitter.
- **V3:** one minute 60/0 (avg 10000, min 8000, max 15000, jitter 500) plus one fully lost
  minute → loss 500 permille, RTT 10000 µs, band 8000..15000, jitter 500 µs.
- **V4:** 60/10 with `rtt_avg` absent → loss 166 permille, no RTT.

## Series

- **Lines (latency, jitter):**
  - A line has one sub-path per run of columns that have a point; a column without a point
    ends the run.
  - Inside a run, each segment is a cubic Bézier. Its control points sit at 1/3 and 2/3 of the
    x step, use the Catmull-Rom slope, and their y is clamped into the segment's y range.
  - A run of a single point is a dot. Every point has a `<title>` with its time and value.
  - The latency chart draws the band as a `minmax` rectangle in each column.
- **Loss:** each measured column gets a bar from the axis to its value. A gap column gets a gap
  band, never a 0 bar.
- **Bands:** `band-outage`, `band-own` and `band-portal` rectangles span the full plot height,
  each with a title.
- **Speed:**
  - Download is a circle and upload a 6x6 square.
  - The idle latency is a short line, read against the right axis in ms.
  - There is one line for each contract speed that is set (`contract down|up offered|guaranteed`).
- **Compliance:**
  - Each judged direction is a point, with class `share met|not_met|not_judged` taken from R-01's
    judgement; download is a circle and upload a square.
  - Horizontal lines: `level full` at 100 % and `level required` at the required level.
  - A share above 150 % is drawn as an up arrow at the top (`share … above`), with its value in
    the title.
- **Empty chart:** the frame plus `<text class="empty">` with the chart's
  `report.chart.<name>.empty` text.
- **Accessibility and style:** every `svg` has `role="img"`, a `<title>` and a `<desc>`. Colours
  come from CSS classes only.

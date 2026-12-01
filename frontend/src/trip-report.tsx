// The report on one generated trip. The server writes every fact in it. When a Claude key is
// set, AI only chooses which of the app's sentences are highlighted.

export type ReportFocus = 'checks' | 'history' | 'weather' | 'build';
export const FOCUS_LABELS: Record<ReportFocus, string> = {
  checks: 'What to check before going',
  history: 'Offer history',
  weather: 'Past weather',
  build: 'How the route was built',
};

type PlanFactor = { key: string; label: string; use: 'used' | 'context' | 'not_checked'; detail: string };
const FACTOR_USE_LABELS: Record<PlanFactor['use'], string> = { used: 'Used', context: 'For context', not_checked: 'Not checked' };

const STATE_LABELS: Record<string, string> = { ok: 'Done', warn: 'Partial', fail: 'Failed', skip: 'Not run' };
// Factors that "What ran" already explains, in the same words.
const IN_WHAT_RAN = new Set(['travel', 'hours', 'traffic', 'news']);
// The "not run" steps that are data the app never looks at.
const NEVER_CHECKED = new Set(['traffic', 'news']);

export type PastOffer = { year: number; offer: string; status: string; source_url: string; source_name: string };

export type ReportData = {
  incomplete?: string[];
  factors: PlanFactor[];
  start?: { lat: number; lon: number };
  total_miles: number;
  funnel: {
    saved_offers: number;
    excluded: { reason: string; offers: number }[];
    matched_businesses: number;
    located_businesses: number | null;
    chosen: number;
    did_not_fit: string[];
  };
  build: { key: string; label: string; state: string; detail: string }[];
  checks: { stop: number; name: string; items: string[] | null }[];
  highlights: { focus: ReportFocus; points: string[]; chosen_by: string };
  weather?: {
    avg_high_f: number;
    avg_low_f: number;
    years_sampled: number;
    days?: { year: number; high_f: number; low_f: number; precip_in: number | null }[] | null;
  };
  stops: { order: number; business_name: string; history: PastOffer[] | null }[];
};

const isWebAddress = (url: string) => /^https?:\/\//i.test(url);

function stateLabel(step: { key: string; state: string }): string {
  if (step.state === 'skip' && NEVER_CHECKED.has(step.key)) return 'Not checked';
  return STATE_LABELS[step.state] ?? step.state;
}

export function TripReport({ report }: { report: ReportData }) {
  const stops = report.stops ?? [];
  const failed = report.build.filter(s => s.state === 'fail').length;
  const partial = report.build.filter(s => s.state === 'warn').length;
  const toCheck = report.checks.filter(c => (c.items?.length ?? 0) > 0);
  const { funnel, weather, highlights } = report;
  const days = weather?.days ?? [];

  return (
    <div className="trip-report">
      <section className="report-glance" aria-label="Trip report at a glance">
        <h3>Trip report</h3>
        <ul className="report-stats">
          <li><strong>{stops.length}</strong> stop{stops.length === 1 ? '' : 's'}</li>
          <li>{report.start ? <><strong>{report.total_miles.toFixed(1)}</strong> straight-line miles</> : <><strong>No route</strong> planned</>}</li>
          <li className={failed > 0 ? 'report-stat--bad' : ''}><strong>{failed}</strong> step{failed === 1 ? '' : 's'} failed</li>
          <li className={partial > 0 ? 'report-stat--warn' : ''}><strong>{partial}</strong> partial</li>
        </ul>
        {highlights.points.length > 0 && (
          <>
            <p className="report-sub">
              Highlights · focus: {FOCUS_LABELS[highlights.focus]}.{' '}
              {highlights.chosen_by === 'claude'
                ? 'AI chose these from sentences the app wrote from this trip’s data.'
                : 'The app chose these; no AI was used.'}
            </p>
            <ul className="report-points">{highlights.points.map(p => <li key={p}>{p}</li>)}</ul>
          </>
        )}
      </section>

      <details open>
        <summary>Check before you go ({toCheck.length} of {stops.length} stops have gaps)</summary>
        <p className="report-sub">No stop is confirmed to honor its offer on the trip date. Call ahead.</p>
        <ul className="report-list">
          {toCheck.map(c => (
            <li key={c.stop}>
              <strong>{c.stop}. {c.name}</strong>
              <ul>{c.items?.map(item => <li key={item}>{item}</li>)}</ul>
            </li>
          ))}
        </ul>
      </details>

      <details>
        <summary>How this trip was built</summary>
        <h4>What ran</h4>
        <ul className="report-list">
          {report.build.map(s => (
            <li key={s.key}>
              <span className={`report-state report-state--${s.state}`}>{stateLabel(s)}</span> <strong>{s.label}</strong>
              <div className="deal-submeta">{s.detail}</div>
            </li>
          ))}
        </ul>
        <h4>How the offers narrowed</h4>
        <table className="report-table">
          <tbody>
            <tr><th scope="row">Saved offers loaded</th><td>{funnel.saved_offers}</td></tr>
            {funnel.excluded.map(e => <tr key={e.reason} className="report-row--sub"><th scope="row">Removed: {e.reason}</th><td>{e.offers} offers</td></tr>)}
            <tr><th scope="row">Businesses matching your conditions</th><td>{funnel.matched_businesses}</td></tr>
            {funnel.located_businesses !== null && <tr><th scope="row">Of those, with a nearby location</th><td>{funnel.located_businesses}</td></tr>}
            <tr><th scope="row">Chosen stops</th><td>{funnel.chosen}</td></tr>
          </tbody>
        </table>
        <p className="report-sub">
          A business can have several offers.
          {funnel.located_businesses !== null && ' Only the best-ranked businesses are searched for a location, so one without a location here may still have a branch nearby.'}
          {funnel.did_not_fit.length > 0 && ` Left out because the times did not fit: ${funnel.did_not_fit.join(', ')}.`}
        </p>
        <h4>What shaped the plan</h4>
        <ul className="report-list">
          {report.factors.filter(f => !IN_WHAT_RAN.has(f.key)).map(f => (
            <li key={f.key}>
              <span className={`factor-use factor-use--${f.use}`}>{FACTOR_USE_LABELS[f.use]}</span> <strong>{f.label}</strong>
              <div className="deal-submeta">{f.detail}</div>
            </li>
          ))}
        </ul>
      </details>

      <details>
        <summary>Past November 11 weather</summary>
        {!weather ? (
          <p className="report-sub">{report.factors.find(f => f.key === 'weather')?.detail ?? 'No weather was loaded.'}</p>
        ) : (
          <>
            <p className="report-sub">What happened on past November 11s near the start. It is not a forecast and did not change the route.</p>
            {days.length > 0 ? (
              <table className="report-table">
                <thead><tr><th scope="col">Year</th><th scope="col">High</th><th scope="col">Low</th><th scope="col">Precipitation</th></tr></thead>
                <tbody>
                  {days.map(d => (
                    <tr key={d.year}>
                      <th scope="row">{d.year}</th>
                      <td>{Math.round(d.high_f)}°F</td>
                      <td>{Math.round(d.low_f)}°F</td>
                      <td>{d.precip_in === null ? 'not recorded' : `${d.precip_in.toFixed(3)} in`}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            ) : (
              <p className="report-sub">Only the summary is saved for this area; results for each year were not loaded.</p>
            )}
            <p className="report-sub">
              A day counts as wet at 0.05 in or more. Average of {weather.years_sampled} sampled years: high {Math.round(weather.avg_high_f)}°F, low {Math.round(weather.avg_low_f)}°F.{' '}
              Source: <a href="https://open-meteo.com/" target="_blank" rel="noopener noreferrer">Open-Meteo ↗</a> historical data.
            </p>
          </>
        )}
      </details>

      <details>
        <summary>Offer history for your stops</summary>
        <p className="report-sub">
          These are the offers saved in this app. A missing year may only mean nothing was collected. Different wording does not
          prove the terms changed; compare the sources.
        </p>
        <ul className="report-list">
          {stops.map(s => {
            const records = s.history ?? [];
            const years = new Set(records.map(r => r.year));
            return (
              <li key={s.order}>
                <strong>{s.order}. {s.business_name}</strong>
                {s.history === null ? <div className="deal-submeta">History was not loaded.</div> : (
                  <>
                    <div className="deal-submeta">
                      {years.size <= 1 ? 'Records from one year only, so there is nothing to compare.' : `Records from ${years.size} years.`}
                    </div>
                    <ul>
                      {records.slice(0, 8).map((r, i) => (
                        <li key={i}>
                          <strong>{r.year}</strong>{r.status !== 'active' && ` (${r.status})`}: {r.offer}{' '}
                          {isWebAddress(r.source_url)
                            ? <a href={r.source_url} target="_blank" rel="noopener noreferrer">{r.source_name || 'source'} ↗</a>
                            : <span className="deal-submeta">No source link saved.</span>}
                        </li>
                      ))}
                    </ul>
                    {records.length > 8 && <div className="deal-submeta">{records.length - 8} older records are not shown.</div>}
                  </>
                )}
              </li>
            );
          })}
        </ul>
      </details>
    </div>
  );
}

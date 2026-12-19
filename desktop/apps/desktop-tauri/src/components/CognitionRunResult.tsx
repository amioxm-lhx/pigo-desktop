import { useTranslation } from "react-i18next";
import type { AociEstimate, AociFinding, AociStep } from "@pi-desktop/shared";

/**
 * Verbatim output of one CLI run (`init`/`scan` or `verify`/`check`).
 *
 * The tool's own words are the diagnostic: an ignored cognition asset, a scope
 * change waiting for approval and a moved binary all fail with a sentence that
 * a re-worded pigo message would lose. Only the verdict and the timing are
 * translated.
 */
export function CognitionRunResult({
  steps,
  estimate,
  findings,
}: {
  steps: AociStep[];
  estimate?: AociEstimate;
  findings?: AociFinding[];
}) {
  const { t } = useTranslation();
  if (steps.length === 0 && !findings?.length) return null;
  return (
    <div className="aoci-run">
      {estimate ? (
        <p className="settings-row-desc">
          {t("settings.aoci.estimate", {
            rounds: estimate.rounds ?? 0,
            parallel: estimate.parallelRounds ?? estimate.rounds ?? 0,
            lines: estimate.sourceLines ?? 0,
          })}
        </p>
      ) : null}
      {steps.map((step) => (
        <div className="aoci-run-step" data-ok={step.ok} key={step.name}>
          <div className="aoci-run-head">
            <code className="im-channel-code">{step.name}</code>
            <span className="aoci-run-verdict">
              {step.ok
                ? t("settings.aoci.stepOk", { ms: step.durationMs })
                : t("settings.aoci.stepFailed", { code: step.code ?? "—" })}
            </span>
          </div>
          {step.stderr.trim() ? (
            <pre className="aoci-run-output">{step.stderr.trim()}</pre>
          ) : null}
          {step.ok ? null : step.stdout.trim() ? (
            <pre className="aoci-run-output">{step.stdout.trim()}</pre>
          ) : null}
        </div>
      ))}
      {findings?.length ? (
        <div className="aoci-run-step" data-ok={false}>
          <div className="aoci-run-head">
            <code className="im-channel-code">
              {t("settings.aoci.findings", { count: findings.length })}
            </code>
          </div>
          <ul className="aoci-run-findings">
            {findings.map((finding) => (
              <li key={`${finding.code}:${finding.target ?? ""}`}>
                <code>{finding.code}</code>
                {finding.target ? ` ${finding.target}` : null}
              </li>
            ))}
          </ul>
        </div>
      ) : null}
    </div>
  );
}
import type { AgentChoice, Settings } from "../lib/api";
import { commandUsesModel, harnessLabel, harnessNames, modelChoices, modelHelp } from "../lib/harness";
import { ModelInput } from "./ModelInput";
import { Labelled } from "./ui";

/** Chooses an agent for one request. `fallback` is what blank fields mean, if not the default in Settings. */
export function DraftAgentFields({ settings, value, onChange, disabled, fallback, help = "Applies only to this draft, not to the workflow's steps." }: {
  settings: Settings;
  value: AgentChoice;
  onChange: (value: AgentChoice) => void;
  disabled?: boolean;
  fallback?: Required<AgentChoice>;
  help?: string;
}) {
  const { config, found, plugins } = settings;
  const usual = fallback?.harness ?? (config.default_harness || "claude");
  const usualModel = fallback?.model ?? config.default_model;
  const harness = value.harness || usual;
  const label = (name: string) => harnessLabel(name, plugins) + (found[name] ? "" : " (not installed)");
  return (
    <div className="grid">
      <Labelled label="Harness" help={help}>
        <select value={value.harness === usual ? "" : value.harness} disabled={disabled} onChange={(e) => onChange({ harness: e.target.value })}>
          <option value="">Default ({label(usual)})</option>
          {harnessNames(config, undefined, plugins).filter((name) => name !== usual).map((name) => (
            <option key={name} value={name} disabled={!found[name]}>{label(name)}</option>
          ))}
        </select>
      </Labelled>
      {commandUsesModel(config, harness, plugins) && (
        <Labelled label="Model" help={modelHelp(config, harness, harness === usual ? fallback?.model : undefined, plugins)}>
          <ModelInput
            choices={modelChoices(config, harness, plugins)}
            value={value.model ?? ""}
            disabled={disabled}
            placeholder={(harness === usual ? usualModel : harness === config.default_harness && config.default_model) || "Harness default"}
            onChange={(e) => onChange({ ...value, model: e.target.value })}
          />
        </Labelled>
      )}
    </div>
  );
}

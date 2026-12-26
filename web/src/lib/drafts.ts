/** Open editors in a run, by path. `from` is the file as it was when editing began. */
export type Drafts = Record<string, { from: string; text: string }>;

export const unsaved = (drafts: Drafts): string[] => Object.keys(drafts).filter((path) => drafts[path].text !== drafts[path].from);

export function without(drafts: Drafts, path: string): Drafts {
  const { [path]: _, ...rest } = drafts;
  return rest;
}

/** After a save. Anything typed while it was under way is still unsaved. */
export function saved(drafts: Drafts, path: string, text: string): Drafts {
  const now = drafts[path];
  return now && now.text !== text ? { ...drafts, [path]: { from: text, text: now.text } } : without(drafts, path);
}

/** Saves every unsaved edit, then sends the decision. A failed save rejects, so that no agent starts on a file without the edit. */
export async function saveThen(drafts: Drafts, save: (path: string, text: string) => Promise<unknown>, send: () => Promise<unknown>): Promise<void> {
  for (const path of unsaved(drafts)) {
    try {
      await save(path, drafts[path].text);
    } catch (e) {
      throw new Error(`Nothing was sent, because ${path} could not be saved: ${(e as Error).message}`);
    }
  }
  await send();
}

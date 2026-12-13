// Job-type chips of the run panel and the job kinds each chip stands for.
// Kinds without a chip (join_group, review_page) are kept as they are when a
// chip is toggled.

export interface KindChip {
  label: string;
  kinds: string[];
}

export const REACTION_KINDS = ['like', 'love', 'care', 'haha', 'wow', 'sad', 'angry'];

export const KIND_CHIPS: KindChip[] = [
  { label: 'Follow', kinds: ['follow'] },
  { label: 'Like page', kinds: ['like_page'] },
  { label: 'Reactions', kinds: REACTION_KINDS },
  { label: 'Comments', kinds: ['commentfb'] },
  { label: 'Shares', kinds: ['share'] },
];

/** A chip is on when any of its kinds is in the list. */
export function chipOn(chip: KindChip, kinds: string[] | null | undefined): boolean {
  const set = new Set(kinds || []);
  return chip.kinds.some((k) => set.has(k));
}

/** Returns the list with the chip's kinds added or removed; other kinds keep their order. */
export function toggleChip(chip: KindChip, kinds: string[] | null | undefined, on: boolean): string[] {
  const cur = (kinds || []).filter((k) => !chip.kinds.includes(k));
  return on ? [...cur, ...chip.kinds] : cur;
}

/** Account states that need a fix before the account can run (mirrors stickyState in app.go). */
export const PROBLEM_STATES = new Set(['Token expired', 'Cookie expired', 'Checkpoint', 'Proxy failed', 'Not accepted', 'Wrong account']);

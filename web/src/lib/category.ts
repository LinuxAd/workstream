import { categories, type Category } from "./api";

export interface CategoryGroup<T> {
  /** Undefined for the uncategorised group. */
  category?: Category;
  items: T[];
}

/**
 * Splits items into non-empty groups, in the fixed category order with uncategorised last. Items keep their order.
 * An invalid category counts as uncategorised, because a workflow that needs fixing can still have one.
 */
export function byCategory<T>(items: T[], categoryOf: (item: T) => string | undefined): CategoryGroup<T>[] {
  const known = (item: T) => categories.find((c) => c === categoryOf(item));
  return [...categories, undefined]
    .map((category) => ({ category, items: items.filter((item) => known(item) === category) }))
    .filter((group) => group.items.length > 0);
}

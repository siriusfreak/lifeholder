// Props without their undefined values: React Aria's props are exact optional properties
// (exactOptionalPropertyTypes), so `placeholder={maybe}` must become «no placeholder at all».
export function defined<T extends Record<string, unknown>>(
  props: T,
): { [K in keyof T]?: Exclude<T[K], undefined> } {
  return Object.fromEntries(Object.entries(props).filter(([, v]) => v !== undefined)) as {
    [K in keyof T]?: Exclude<T[K], undefined>
  }
}

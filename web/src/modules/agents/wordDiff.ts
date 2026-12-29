// A word diff of two short texts (an instruction's accepted and new version): the longest common
// run of words stays, the rest is marked removed or added. Whitespace stays with the word before it.
export type DiffPart = { op: 'same' | 'del' | 'ins'; text: string }

function words(s: string): string[] {
  return s.match(/\S+\s*/g) ?? []
}

export function wordDiff(before: string, after: string): DiffPart[] {
  const a = words(before)
  const b = words(after)
  // lcs[i][j]: the common run length of a[i:] and b[j:].
  const lcs = Array.from({ length: a.length + 1 }, () => new Array<number>(b.length + 1).fill(0))
  for (let i = a.length - 1; i >= 0; i--) {
    for (let j = b.length - 1; j >= 0; j--) {
      const row = lcs[i] as number[]
      row[j] =
        a[i]?.trim() === b[j]?.trim()
          ? ((lcs[i + 1] as number[])[j + 1] as number) + 1
          : Math.max((lcs[i + 1] as number[])[j] as number, row[j + 1] as number)
    }
  }
  const out: DiffPart[] = []
  const push = (op: DiffPart['op'], text: string) => {
    const last = out[out.length - 1]
    if (last && last.op === op) last.text += text
    else out.push({ op, text })
  }
  let i = 0
  let j = 0
  while (i < a.length && j < b.length) {
    if (a[i]?.trim() === b[j]?.trim()) {
      push('same', b[j] as string)
      i++
      j++
    } else if (((lcs[i + 1] as number[])[j] as number) >= ((lcs[i] as number[])[j + 1] as number)) {
      push('del', a[i] as string)
      i++
    } else {
      push('ins', b[j] as string)
      j++
    }
  }
  while (i < a.length) push('del', a[i++] as string)
  while (j < b.length) push('ins', b[j++] as string)
  return out
}

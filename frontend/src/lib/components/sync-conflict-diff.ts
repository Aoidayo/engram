export type DiffLine = { before: string; changed: string; after: string; differs: boolean };

function changedLine(line: string, other = ''): DiffLine {
  // Compare code points so a surrogate pair stays within one highlight segment.
  const a = Array.from(line);
  const b = Array.from(other);
  let first = 0;
  while (first < a.length && a[first] === b[first]) first++;
  let end = a.length;
  let otherEnd = b.length;
  while (end > first && otherEnd > first && a[end - 1] === b[otherEnd - 1]) {
    end--;
    otherEnd--;
  }
  return {
    before: a.slice(0, first).join(''), changed: a.slice(first, end).join(''),
    after: a.slice(end).join(''), differs: true,
  };
}

export function diffSource(local: string, remote: string): [DiffLine[], DiffLine[]] {
  const a = local.split('\n');
  const b = remote.split('\n');
  const left = a.map(before => ({ before, changed: '', after: '', differs: false }));
  const right = b.map(before => ({ before, changed: '', after: '', differs: false }));
  let start = 0;
  while (start < Math.min(a.length, b.length) && a[start] === b[start]) start++;
  let endA = a.length;
  let endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--;
    endB--;
  }
  const height = endA - start;
  const width = endB - start;
  const stride = width + 1;
  // Keep comparisons responsive for large pasted fields.
  const lcs = height * width <= 65536 && height && width ? new Uint16Array((height + 1) * stride) : undefined;
  if (lcs) {
    for (let i = height - 1; i >= 0; i--) {
      for (let j = width - 1; j >= 0; j--) {
        lcs[i * stride + j] = a[start + i] === b[start + j]
          ? 1 + lcs[(i + 1) * stride + j + 1]!
          : Math.max(lcs[(i + 1) * stride + j]!, lcs[i * stride + j + 1]!);
      }
    }
  }

  let fromA = start;
  let fromB = start;
  function markUntil(toA: number, toB: number) {
    for (let i = fromA; i < toA; i++) left[i] = changedLine(a[i]!, fromB + i - fromA < toB ? b[fromB + i - fromA] : undefined);
    for (let j = fromB; j < toB; j++) right[j] = changedLine(b[j]!, fromA + j - fromB < toA ? a[fromA + j - fromB] : undefined);
  }
  if (lcs) {
    let i = start;
    let j = start;
    while (i < endA && j < endB) {
      if (a[i] === b[j]) {
        markUntil(i, j);
        fromA = ++i;
        fromB = ++j;
      } else if (lcs[(i - start + 1) * stride + j - start]! >= lcs[(i - start) * stride + j - start + 1]!) {
        i++;
      } else {
        j++;
      }
    }
  }
  markUntil(endA, endB);
  return [left, right];
}

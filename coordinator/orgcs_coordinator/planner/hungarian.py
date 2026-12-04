"""Minimum-cost assignment (Hungarian / Jonker-Volgenant potentials), O(n^2 m). Rectangular: min(n, m) pairs."""


def hungarian(cost):
    """cost: list of rows of finite numbers. -> [(row, col)] minimising the total cost."""
    n = len(cost)
    m = len(cost[0]) if n else 0
    if not n or not m:
        return []
    tr = n > m
    if tr:
        cost = [list(r) for r in zip(*cost)]
        n, m = m, n
    inf = float('inf')
    u, v, p, way = [0.] * (n + 1), [0.] * (m + 1), [0] * (m + 1), [0] * (m + 1)
    for i in range(1, n + 1):
        p[0], j0 = i, 0
        minv, used = [inf] * (m + 1), [False] * (m + 1)
        while True:
            used[j0] = True
            i0, delta, j1 = p[j0], inf, 0
            for j in range(1, m + 1):
                if not used[j]:
                    cur = cost[i0 - 1][j - 1] - u[i0] - v[j]
                    if cur < minv[j]:
                        minv[j], way[j] = cur, j0
                    if minv[j] < delta:
                        delta, j1 = minv[j], j
            for j in range(m + 1):
                if used[j]:
                    u[p[j]] += delta
                    v[j] -= delta
                else:
                    minv[j] -= delta
            j0 = j1
            if p[j0] == 0:
                break
        while j0:
            j1 = way[j0]
            p[j0] = p[j1]
            j0 = j1
    res = [(p[j] - 1, j - 1) for j in range(1, m + 1) if p[j]]
    return [(c, r) for r, c in res] if tr else res

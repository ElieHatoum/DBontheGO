#!/usr/bin/env python3
"""Lit bench/results.txt et génère les graphiques log-log dans bench/*.png."""
import sys

sys.dont_write_bytecode = True

import os
import re
from collections import defaultdict

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt

HERE = os.path.dirname(os.path.abspath(__file__))
RESULTS = os.path.join(HERE, "results.txt")

if not os.path.isfile(RESULTS):
    sys.exit(f"erreur : {RESULTS} introuvable (lancer bench/run.sh d'abord)")

# data[(benchmark, variant-path)][N] = {unit: value}
data = defaultdict(dict)
line_re = re.compile(r"^(Benchmark\S+?)(?:-\d+)?\s+(\d+)\s+(.*)$")
with open(RESULTS) as f:
    for line in f:
        m = line_re.match(line.strip())
        if not m:
            continue
        name, _, rest = m.groups()
        parts = name.split("/")
        nm = re.fullmatch(r"N=(\d+)", parts[-1])
        if not nm:
            continue
        metrics = {}
        toks = rest.split()
        for i in range(0, len(toks) - 1, 2):
            metrics[toks[i + 1]] = float(toks[i])
        data[("/".join(parts[:-1]))][int(nm.group(1))] = metrics

if not data:
    sys.exit(f"erreur : aucune ligne de benchmark exploitable dans {RESULTS}")

LABEL = {"ns/op": "temps par opération (ns/op)", "ns/elem": "temps par élément (ns/élément)"}
STYLE = {  # couleur, marqueur
    "btree": ("#1f77b4", "o"), "hash": ("#d62728", "s"), "slice": ("#2ca02c", "^"),
    "fullscan": ("#d62728", "s"), "index": ("#1f77b4", "o"),
    "before": ("#d62728", "s"), "after": ("#1f77b4", "o"),
    "single": ("#d62728", "s"), "batch": ("#1f77b4", "o"),
}
FALLBACK = ["#1f77b4", "#ff7f0e", "#2ca02c", "#d62728", "#9467bd"]


def series(prefix, metric):
    """{variant: ([N...], [value...])} pour les benchmarks dont le nom commence par prefix + '/'."""
    out = {}
    for key, by_n in data.items():
        if key.startswith(prefix + "/"):
            variant = key[len(prefix) + 1:]
            pts = sorted((n, m[metric]) for n, m in by_n.items() if metric in m)
            if pts:
                out[variant] = ([p[0] for p in pts], [p[1] for p in pts])
    return out


def draw(ax, ser, metric, title, order=None):
    names = order or sorted(ser)
    for i, v in enumerate(n for n in names if n in ser):
        xs, ys = ser[v]
        color, marker = STYLE.get(v, (FALLBACK[i % len(FALLBACK)], "o"))
        ax.plot(xs, ys, marker=marker, color=color, label=v, linewidth=1.8)
    ax.set_xscale("log")
    ax.set_yscale("log")
    ax.set_xlabel("N (nombre de clés / lignes)")
    ax.set_ylabel(LABEL.get(metric, metric))
    ax.set_title(title)
    ax.grid(True, which="both", alpha=0.3)
    ax.legend()


def chart(filename, prefix, metric, title, order=None):
    ser = series(prefix, metric)
    if not ser:
        print(f"attention : pas de données pour {prefix} ({metric})", file=sys.stderr)
        return
    fig, ax = plt.subplots(figsize=(7, 4.5))
    draw(ax, ser, metric, title, order)
    fig.tight_layout()
    fig.savefig(os.path.join(HERE, filename), dpi=150)
    plt.close(fig)


store_ops = {
    "InsertRandom": ("ns/elem", "Insertion aléatoire"),
    "InsertSequential": ("ns/elem", "Insertion séquentielle"),
    "Get": ("ns/op", "Lecture ponctuelle (Get)"),
    "ScanRange": ("ns/op", "Scan de 100 clés"),
    "Delete": ("ns/elem", "Suppression aléatoire"),
}
for op, (metric, title) in store_ops.items():
    ser = {}
    for impl in ("btree", "hash", "slice"):
        s = series(f"BenchmarkStore/{impl}", metric).get(op)
        if s:
            ser[impl] = s
    if ser:
        fig, ax = plt.subplots(figsize=(7, 4.5))
        draw(ax, ser, metric, f"Store : {title}", ["btree", "hash", "slice"])
        fig.tight_layout()
        fig.savefig(os.path.join(HERE, f"store_{op}.png"), dpi=150)
        plt.close(fig)

chart("secondary_index.png", "BenchmarkSecondaryIndex", "ns/op",
      "Index secondaire : select ... where a = v", ["fullscan", "index"])
chart("range_query.png", "BenchmarkRangeQuery", "ns/op",
      "Requête par intervalle de clé primaire (100 lignes)", ["hash", "btree"])
chart("group_commit.png", "BenchmarkGroupCommit", "ns/elem",
      "Group commit : N INSERT d'une ligne vs un INSERT de N lignes", ["single", "batch"])
chart("index_maintenance.png", "BenchmarkIndexMaintenance", "ns/elem",
      "Coût de maintenance des index (INSERT)", ["idx=0", "idx=1", "idx=2", "idx=3"])

# Compaction : temps d'ouverture et taille du fichier
t = series("BenchmarkCompaction", "ns/op")
sz = series("BenchmarkCompaction", "file-bytes")
if t:
    fig, (a1, a2) = plt.subplots(1, 2, figsize=(12, 4.5))
    draw(a1, t, "ns/op", "Compaction : temps d'ouverture (Open + Close)", ["before", "after"])
    draw(a2, sz, "file-bytes", "Compaction : taille du fichier de log", ["before", "after"])
    a2.set_ylabel("taille du fichier (octets)")
    fig.tight_layout()
    fig.savefig(os.path.join(HERE, "compaction.png"), dpi=150)
    plt.close(fig)

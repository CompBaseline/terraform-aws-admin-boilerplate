---
name: graphify-code
description: >-
  Trace callers, impact, paths, and related code or documents in a pinned local or shared Terraform and Go knowledge graph, using source verification and freshness reporting. Use for structural lookup (「グラフで調べて」). Use $graphify to build a graph and $repo-truth for broader factual questions.
---

# Graphify Code

## 1. Confirm the pinned version

Read the declared Graphify version in [mise.toml](../../../mise.toml) and the locked version in [pylock.graphify.toml](../../../python/pylock.graphify.toml). Use the same pinned Python tool runner for every query. Compare the runtime version when it is known. For the shared graph, also compare the producer version printed by the fetch command. If the runtime is absent or mismatched, report both the declaration and what the runtime reported. Installation and changes to the lock follow the repository tooling policy.

## 2. Select a graph and check freshness

Confirm whether the question concerns the current worktree or the PR base. The local graph is selected by default only when its scope matches the question. For the base, select the shared graph using the source-resolution, validation and fetch procedure in $graphify. Keep the same graph path throughout a query. Fetch the base at most once for a given run. If a shared graph fails provenance validation, forward the error and stop the graph query.

Record the graph path, generating commit, current HEAD and one of the five freshness states in $graphify. For a local graph, read the generating commit from its metadata and compare it with HEAD using Git ancestry. If either commit cannot be resolved or shallow history cannot distinguish ancestry, use the unknown state. For a graph behind HEAD, inspect the changes that affect the subject. For an ahead, diverged or unknown graph, verify the missing scope from source and qualify the result. Record whether uncommitted changes are covered by the local graph. For a shared graph, read the validated provenance before using any claim about document coverage.

## 3. Query the selected graph

Compose the question as a concrete symbol or two to four search terms. Use the existing Make wrapper with both arguments. It forwards the question and graph path to the pinned runtime.

```sh
make graphify-query Q='aws_s3_bucket.this を参照しているもの' GRAPH=tmp/graphify/graphify-out/graph.json
make graphify-affected Q='<node-id>' GRAPH=tmp/graphify/graphify-out/graph.json
make graphify-path Q='<source-node-id>' TO='<target-node-id>' GRAPH=tmp/graphify/graphify-out/graph.json
make graphify-explain Q='<node-id>' GRAPH=tmp/graphify/graphify-out/graph.json
```

- For callers and impact, trace the definition to the direct references, then follow their callers. For Terraform follow both the module edge and its input and output bindings. For Go, trace both the interface call and implementations and registration sites.
- For ambiguous symbols, disambiguate with the node ID and source file. Narrow a truncated result to the relevant start node and scope.
- For a path, confirm the ordered nodes and edge directions. Check the reverse or repeat the command with `UNDIRECTED=1` when a directed path is missing, and report the direction you actually found.
- For an explanation or related code and documents, open the returned nodes and inspect their adjacency and source locations. If the graph contains no applicable nodes, use scoped source search and report the limitation.
- Restrict the work to structural queries. Existing graph construction is governed by $graphify, including the AST-only extraction, and needs a separate request when the user asked only for lookup.

## 4. Verify from the files

Open the original locations and cite them. Check the public interface, its concrete implementation and its registration or module call sites before making a reachability or absence claim. Read the tests or declarations that enforce the behavior. Graph results are leads. State what you could verify and what remains outside the checked scope in Japanese.

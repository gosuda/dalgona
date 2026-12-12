def build(spec):
    goal = spec.get("goal", "Deliver the requested change")
    slices = spec.get("slices", [])
    if len(slices) == 0:
        slices = [
            {"id": "build_core", "role": "builder", "prompt": "Implement core changes for: " + goal, "writes": ["internal/**"]},
            {"id": "build_docs", "role": "writer", "prompt": "Update documentation for: " + goal, "writes": ["docs/**"]},
        ]
    nodes = [
        {"id": "plan", "role": "lead", "prompt": "Produce a concise plan with territory boundaries for: " + goal, "needs": [], "writes": []},
        {"id": "critique_advisor", "role": "advisor", "prompt": "Review the plan for correctness, invariants, and edge cases: " + goal, "needs": ["plan"], "writes": []},
        {"id": "critique_taste", "role": "taste", "prompt": "Review the plan for minimalism, clarity, and design taste: " + goal, "needs": ["plan"], "writes": []},
    ]
    build_ids = []
    for item in slices:
        node_id = item["id"]
        build_ids.append(node_id)
        nodes.append({
            "id": node_id,
            "role": item.get("role") or "builder",
            "editStyle": item.get("editStyle") or "",
            "prompt": item.get("prompt") or ("Implement slice " + node_id + " for: " + goal),
            "needs": ["critique_advisor", "critique_taste"],
            "writes": item.get("writes", []),
        })
    nodes.append({
        "id": "verify",
        "role": "verifier",
        "prompt": "Run independent oracle verification and a taste audit for: " + goal + "\nRun the relevant tests and report the commands and results. Do not edit project files. Keep scratch files under .dalgona-verify/ and remove your files when done.",
        "needs": build_ids,
        "writes": [".dalgona-verify/**"],
    })
    return {"recipe": "boost", "nodes": nodes}

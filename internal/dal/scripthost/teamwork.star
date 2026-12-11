def build(spec):
    goal = spec.get("goal", "Coordinate specialist delivery")
    slices = spec.get("slices", [])
    if len(slices) == 0:
        slices = [
            {"id": "worker_core", "role": "specialist", "prompt": "Execute core specialist slice and report via postbox for: " + goal, "writes": ["internal/**"]},
            {"id": "worker_ui", "role": "specialist", "prompt": "Execute interface specialist slice and report via postbox for: " + goal, "writes": ["web/**"]},
        ]
    nodes = [
        {"id": "lead", "role": "coordinator", "prompt": "Coordinate specialist workers and publish turn-boundary guidance for: " + goal, "needs": [], "writes": []},
    ]
    worker_ids = []
    for item in slices:
        node_id = item["id"]
        worker_ids.append(node_id)
        nodes.append({
            "id": node_id,
            "role": item.get("role") or "specialist",
            "editStyle": item.get("editStyle") or "",
            "prompt": item.get("prompt") or ("Execute specialist slice " + node_id + " for: " + goal),
            "needs": ["lead"],
            "writes": item.get("writes", []),
        })
    nodes.append({
        "id": "integrate",
        "role": "lead",
        "prompt": "Review specialist postbox updates and confirm integrated result for: " + goal,
        "needs": worker_ids,
        "writes": [],
    })
    return {"recipe": "teamwork", "nodes": nodes}

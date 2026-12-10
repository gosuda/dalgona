def build(spec):
    goal = spec.get("goal", "Coordinate specialist delivery")
    slices = spec.get("slices", [])
    if len(slices) == 0:
        slices = [
            {"id": "worker_core", "profile": "specialist", "prompt": "Execute core specialist slice and report via postbox for: " + goal, "writes": ["internal/**"]},
            {"id": "worker_ui", "profile": "specialist", "prompt": "Execute interface specialist slice and report via postbox for: " + goal, "writes": ["web/**"]},
        ]
    nodes = [
        {"id": "lead", "profile": "coordinator", "prompt": "Coordinate specialist workers and publish turn-boundary guidance for: " + goal, "needs": [], "writes": []},
    ]
    worker_ids = []
    for item in slices:
        node_id = item["id"]
        worker_ids.append(node_id)
        nodes.append({
            "id": node_id,
            "profile": item.get("profile", "specialist"),
            "prompt": item.get("prompt", "Execute specialist slice " + node_id + " for: " + goal),
            "needs": ["lead"],
            "writes": item.get("writes", []),
        })
    nodes.append({
        "id": "integrate",
        "profile": "lead",
        "prompt": "Review specialist postbox updates and confirm integrated result for: " + goal,
        "needs": worker_ids,
        "writes": [],
    })
    return {"recipe": "teamwork", "nodes": nodes}

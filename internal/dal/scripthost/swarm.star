def build(spec):
    goal = spec.get("goal", "Execute leased swarm tasks")
    slices = spec.get("slices", [])
    if len(slices) == 0:
        slices = [
            {"id": "lease_a", "role": "worker", "prompt": "Claim lease A, heartbeat progress via postbox, and execute: " + goal, "writes": ["pkg_a/**"]},
            {"id": "lease_b", "role": "worker", "prompt": "Claim lease B, heartbeat progress via postbox, and execute: " + goal, "writes": ["pkg_b/**"]},
        ]
    nodes = [
        {"id": "board", "role": "coordinator", "prompt": "Initialize shared postbox message board and task leases for: " + goal, "needs": [], "writes": []},
    ]
    worker_ids = []
    for item in slices:
        node_id = item["id"]
        worker_ids.append(node_id)
        nodes.append({
            "id": node_id,
            "role": item.get("role") or "worker",
            "editStyle": item.get("editStyle") or "",
            "prompt": item.get("prompt") or ("Claim lease " + node_id + " and complete: " + goal),
            "needs": ["board"],
            "writes": item.get("writes", []),
        })
    nodes.append({
        "id": "settle",
        "role": "verifier",
        "prompt": "Verify swarm leases, postbox receipts, and stagnation status for: " + goal,
        "needs": worker_ids,
        "writes": [],
    })
    return {
        "recipe": "swarm",
        "nodes": nodes,
        "lease": {
            "max_lease_idle_seconds": spec.get("max_lease_idle_seconds", 300),
            "heartbeat_seconds": spec.get("heartbeat_seconds", 30),
            "max_stagnation_failures": spec.get("max_stagnation_failures", 3),
        },
    }

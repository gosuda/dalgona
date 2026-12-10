goal = data.get("goal", "")
roles = data.get("roles", ["builder", "reviewer"])
model_name = data.get("model", None)

ctx.log("teamwork: lead scoping " + goal)
lead_id = ctx.spawn("Lead task breakdown for: " + goal, model=model_name)
lead = ctx.wait([lead_id])[0]

worker_ids = []
for role in roles:
    worker_ids.append(ctx.spawn("Role " + role + " execute for: " + goal + "\nLead:\n" + lead, model=model_name))
outputs = ctx.wait(worker_ids)

workers = {}
for i in range(len(roles)):
    workers[roles[i]] = outputs[i]

{
    "recipe": "teamwork",
    "goal": goal,
    "lead": lead,
    "workers": workers,
}

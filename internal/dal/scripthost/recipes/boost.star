goal = data.get("goal", "")
slices = data.get("slices", ["implement"])
model_name = data.get("model", None)

ctx.log("boost: planning " + goal)
plan_id = ctx.spawn("Plan implementation for: " + goal, model=model_name)
plan = ctx.wait([plan_id])[0]

arch_id = ctx.spawn("Architecture critique for " + goal + "\nPlan:\n" + plan, model=model_name)
taste_id = ctx.spawn("Simplicity and taste critique for " + goal + "\nPlan:\n" + plan, model=model_name)
critiques = ctx.wait([arch_id, taste_id])

build_ids = []
for slice_name in slices:
    build_ids.append(ctx.spawn("Build slice " + slice_name + " for: " + goal, model=model_name))
builds = ctx.wait(build_ids)

verify_id = ctx.spawn("Independent verification for: " + goal, model=model_name)
verification = ctx.wait([verify_id])[0]

{
    "recipe": "boost",
    "goal": goal,
    "plan": plan,
    "critiques": critiques,
    "builds": builds,
    "verification": verification,
}

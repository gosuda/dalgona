goal = data.get("goal", "")
tasks = data.get("tasks", [goal])
model_name = data.get("model", None)

ctx.log("swarm: dispatching " + str(len(tasks)) + " tasks")
ids = []
for task in tasks:
    ids.append(ctx.spawn("Swarm worker claim task: " + task, model=model_name))
results = ctx.wait(ids)

completed = []
for i in range(len(tasks)):
    completed.append({"task": tasks[i], "result": results[i]})

{
    "recipe": "swarm",
    "goal": goal,
    "completed": completed,
}

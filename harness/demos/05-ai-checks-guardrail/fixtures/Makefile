# The build stops when the check of the German texts fails.
app:
	@kapi check app.json --target app.de.json --target-lang de --dnt "Acme Cloud"
	@tar -czf app.tgz app.json app.de.json && echo "Built app.tgz"

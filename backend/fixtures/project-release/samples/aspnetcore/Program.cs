var app = WebApplication.CreateBuilder(args).Build();
app.MapGet("/health", () => Results.Text(File.ReadAllText(Path.Combine(app.Environment.ContentRootPath, "version.txt"))));
app.Run();

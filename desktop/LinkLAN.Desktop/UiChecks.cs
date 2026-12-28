using System.IO;
using System.Text.Json;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Threading;

namespace LinkLAN.Desktop;

public static class UiChecks
{
    static void CheckBridgeArguments()
    {
        var live = Program.BridgeArguments(["--show", "--allow-http"]);
        Assert(!live.Check && !live.Preview && live.Arguments.SequenceEqual(["--allow-http"]), "live arguments changed");
        foreach (string[] options in new string[][] {
            ["--ui-preview-theme", "dark"], ["--ui-preview-language=en"], ["--ui-preview-dpi", "144"],
            ["--ui-preview-large"], ["--ui-preview-theme"] })
        {
            var args = Program.BridgeArguments(options);
            Assert(args.Preview && !args.Check && args.Arguments.SequenceEqual(options.Prepend("--ui-preview")), "preview option could open live profile");
        }
        var disabled = Program.BridgeArguments(["--ui-preview=false", "--headless"]);
        Assert(disabled.Preview && disabled.Arguments.SequenceEqual(["--ui-preview"]), "preview isolation can be disabled");
        var check = Program.BridgeArguments(["--ui-check", "--ui-preview", "--ui-preview-large=false"]);
        Assert(check.Check && check.Preview && check.Arguments[0] == "--ui-preview-large" && !check.Arguments.Contains("--ui-preview-large=false"), "UI check lost large preview");
    }

    static void CheckNetworkActions(MainShell shell)
    {
        var vm = shell.VM;
        var peer = vm.Networks.Single(n => n.Id == vm.State.ActiveNetworkId).Children[1];
        var menu = shell.Context(peer).Items.OfType<MenuItem>().ToList();
        foreach (var label in new[] { "Пинг", "Общие папки", "Удалённый рабочий стол" })
            Assert(!menu.Single(m => Equals(m.Header, vm.L[label])).IsEnabled, "preview can start a real network action");
        Assert(MainShell.NodeAt(shell.Tree) == null, "empty tree space has a command target");
        var cell = Descendants<TextBlock>(shell.Tree).First(t => t.IsVisible &&
            System.Windows.Automation.AutomationProperties.GetAutomationId(t) == "PeerIp");
        Assert(MainShell.NodeAt(cell) == cell.DataContext, "peer command targets a different row");

        var test = new MainVM();
        void Change(string status, string language = "ru", bool blocked = false) => test.Apply(new PublicState
        {
            Version = "test", Settings = new Preferences { Language = language },
            Networks = [new NetworkInfo { Id = "new", Name = "LAN", Status = status, Blocked = blocked }]
        });
        Change("pending");
        var row = test.Networks.Single();
        bool CanConnect() => shell.Context(row).Items.OfType<MenuItem>().First().IsEnabled;
        Assert(!CanConnect() && row.Name == "LAN" && row.AccessLabel == "Ожидает принятия", "pending membership indistinguishable");
        Change("pending", "en");
        Assert(row.AccessLabel == "Pending approval", "membership status not translated");
        Change("approved");
        Assert(ReferenceEquals(row, test.Networks.Single()) && CanConnect() && row.AccessLabel == "", "approval did not update existing row");
        Change("approved", blocked: true);
        Assert(!CanConnect() && row.AccessLabel != "", "blocked network can connect");
        Change("blocked");
        Assert(!CanConnect() && !shell.Context(row).Items.OfType<MenuItem>().Last().IsEnabled, "blocked member can leave or connect");
    }

    public static async Task<int> Run(MainShell shell, string[] args)
    {
        int index = Array.IndexOf(args, "--validation-dir"); string path = index >= 0 && index + 1 < args.Length ? Path.GetFullPath(args[index + 1]) : Path.Combine(AppContext.BaseDirectory, "validation"); Directory.CreateDirectory(path); var results = new List<object>(); try
        {
            CheckBridgeArguments();
            shell.Window.Show(); await Layout(); Assert(shell.VM.Networks.Count == 50, "large fixture missing"); var first = shell.VM.Networks[0].Children[0]; Assert(shell.VM.Networks[0].Children[1].Name == shell.VM.Networks[0].Children[2].Name, "duplicate-name fixture missing");
            CheckNetworkActions(shell);
            foreach (string theme in new[] { "light", "dark" }) foreach (double scale in new[] { 1.0, 1.25, 1.5, 1.75, 2.0 }) foreach (int width in new[] { 320, 360, 420 })
            {
                Appearance.Apply(theme, true); shell.VM.RefreshAppearance(); shell.Window.Width = width; shell.Window.Height = 500; var root = (FrameworkElement)shell.Window.Content; root.LayoutTransform = new ScaleTransform(scale, scale); shell.Window.Width = width * scale; shell.Window.Height = 500 * scale; await Layout(); var power = shell.Find<Button>("PowerButton"); power.Focus(); await Layout(); Assert(power.FocusVisualStyle == null, "power has rectangular default focus visual"); Assert(power.ActualWidth == 54 && power.ActualHeight == 54, "power circle stretched");
                for (int n = 0; n < 8; n++) { shell.Window.Width = (width + 30 + n) * scale; await Layout(); shell.Window.Width = width * scale; await Layout(); }
                // Compare the retained frame after resizing with an explicit full repaint at
                // the same final geometry. Scroll extent estimation may legitimately
                // change after the first layout; it is not a stale-pixel artifact.
                await Layout(); var after = Capture(shell.Window);
                Invalidate(root); root.UpdateLayout(); await Layout(); var clean = Capture(shell.Window);
                Assert(after.PixelWidth == clean.PixelWidth && after.PixelHeight == clean.PixelHeight, "resize geometry drift");
                if (!Pixels(after).SequenceEqual(Pixels(clean))) { Save(after, Path.Combine(path, "resize-before.png")); Save(clean, Path.Combine(path, "resize-clean.png")); throw new InvalidOperationException("retained frame differs from full repaint at " + width + " / " + scale); }
                var ips = Descendants<TextBlock>(shell.Tree).Where(t => t.IsVisible && System.Windows.Automation.AutomationProperties.GetAutomationId(t) == "PeerIp").ToArray();
                Assert(ips.Length > 0, "no IP cells rendered"); foreach (var ip in ips)
                {
                    Assert(ip.Text.Count(c => c == '.') == 3, "invalid IP cell"); Assert(ip.ActualWidth <= 104.5, "IP escaped its reserved column"); Assert(ip.HorizontalAlignment == HorizontalAlignment.Left, "IP addresses are right aligned"); Assert(ip.FontSize == 12, "peer text is too small");
                    var row = VisualTreeHelper.GetParent(ip) as FrameworkElement; Assert(row != null && Math.Abs(row.ActualHeight - 22) < 1, "peer row height differs from reference");
                }
                foreach (var icon in Descendants<Canvas>(shell.Tree).Where(e => e.IsVisible && System.Windows.Automation.AutomationProperties.GetAutomationId(e) == "PeerSignal"))
                {
                    var cross = icon.Children.OfType<System.Windows.Shapes.Path>().Single(); var bars=icon.Children.OfType<System.Windows.Shapes.Rectangle>().ToArray();var node=(NodeVM)icon.DataContext;var firstBar=bars[node.Online?0:1];
                    Assert(node.Online||cross.Data.Bounds.Right + cross.StrokeThickness / 2 + 1 <= Canvas.GetLeft(firstBar), "offline cross overlaps signal bars");
                    Assert((cross.Visibility == Visibility.Visible) == !node.Online, "offline cross does not match presence"); Assert(icon.ActualWidth == 19, "presence status shifted the computer name");Assert((bars[0].Visibility==Visibility.Visible)==node.Online,"offline glyph does not replace shortest bar");
                }
                var name = $"main-{theme}-{width}-{(int)(scale * 100)}"; Save(after, Path.Combine(path, name + ".png")); results.Add(new { name, passed = true, width, scale });
            }
            ((FrameworkElement)shell.Window.Content).LayoutTransform = Transform.Identity;
            shell.BeginRename(); await Layout(); Assert(shell.VM.Renaming && shell.Find<TextBox>("NameEditor").IsVisible, "inline editor did not open");
            string originalName = shell.VM.ComputerName; shell.VM.RenameDraft = "discarded"; shell.CancelRename(); Assert(shell.VM.ComputerName == originalName && !shell.VM.Renaming, "Escape changed device name");
            shell.BeginRename(); await Layout(); shell.VM.RenameDraft = ""; await shell.CommitRename(); Assert(shell.VM.Renaming && shell.VM.ComputerName == originalName, "empty name saved");
            shell.VM.RenameDraft = "Renamed preview"; bool connectedBefore = shell.VM.Connected; await shell.CommitRename(); Assert(!shell.VM.Renaming && shell.VM.ComputerName == "Renamed preview" && shell.VM.Connected == connectedBefore, "rename interrupted connection");
            shell.BeginRename(); await Layout(); Save(Capture(shell.Window), Path.Combine(path, "inline-rename.png")); shell.CancelRename();
            var properties = Dialogs.PropertiesWindow(shell, first); properties.Show(); await Layout(); Assert(Descendants<GroupBox>(properties).Count() == 3, "properties sections missing"); Save(Capture(properties), Path.Combine(path, "properties.png")); properties.Close();
            foreach (MenuItem item in shell.Find<Menu>("TopMenu").Items) { item.IsSubmenuOpen = true; await Layout(); item.IsSubmenuOpen = false; }
            foreach (var node in new[] { shell.VM.Networks[0], first }) { var context = shell.Context(node); context.PlacementTarget = shell.Tree; context.IsOpen = true; await Layout(); Save(Capture(context), Path.Combine(path, node.IsNetwork ? "network-menu.png" : "peer-menu.png")); context.IsOpen = false; }
            var tooltip = new ToolTip { Content = first.Tip, PlacementTarget = shell.Tree, IsOpen = true }; await Layout(); Save(Capture(tooltip), Path.Combine(path, "tooltip.png")); tooltip.IsOpen = false;
            ((FrameworkElement)shell.Window.Content).LayoutTransform = Transform.Identity; shell.Window.Width = 540; shell.Window.Height = 600; await shell.Patch(new { language = "en", theme = "light" }); Assert(shell.VM.L["Система"] == "System", "language did not apply"); Assert(ReferenceEquals(first, shell.VM.Networks[0].Children[0]), "refresh recreated peer rows"); await shell.Engine.Call("disconnect"); await shell.Refresh(); Assert(!shell.VM.Connected, "power off did not reach engine"); await shell.Engine.Call("connect", new { networkId = "preview-1" }); await shell.Refresh(); Assert(shell.VM.Connected, "power on did not reach engine"); await shell.Patch(new { language = "ru", theme = "light" });
            for (int page = 0; page < 6; page++) { var dialog = Dialogs.Settings(shell, page); dialog.Show(); await Layout(); Save(Capture((FrameworkElement)dialog.Content), Path.Combine(path, $"settings-{page}.png")); dialog.Close(); }
            Assert(LayoutPolicy.RestoreWidth(new Preferences { Window = new WindowPosition { Width = 571 }, WindowLayoutVersion = 0 }) == 360, "legacy wide window was not compacted");
            Assert(LayoutPolicy.RestoreWidth(new Preferences { Window = new WindowPosition { Width = 420 }, WindowLayoutVersion = 1 }) == 420, "user resize was overwritten");
            await CompactReview(shell, path);
            await shell.Engine.Call("shutdown"); await Task.Delay(200); var clock = System.Diagnostics.Stopwatch.StartNew(); bool stopped = false; try { await shell.Engine.State().WaitAsync(TimeSpan.FromSeconds(3)); } catch (IOException) { stopped = true; }
            Assert(stopped && clock.Elapsed.TotalSeconds < 2, "worker exit left a pending UI request");
            File.WriteAllText(Path.Combine(path, "wpf-check.json"), JsonSerializer.Serialize(new { passed = true, framework = "WPF", cases = results, duplicateNames = true, stableRows = true, enginePower = true }, new JsonSerializerOptions { WriteIndented = true })); return 0;
        }
        catch (Exception e) { File.WriteAllText(Path.Combine(path, "wpf-check.json"), JsonSerializer.Serialize(new { passed = false, error = e.ToString(), cases = results }, new JsonSerializerOptions { WriteIndented = true })); return 1; }
    }
    static async Task CompactReview(MainShell shell, string path)
    {
        var snapshot = await shell.Engine.State();
        var state = JsonSerializer.Deserialize<PublicState>(JsonSerializer.Serialize(snapshot, EngineClient.Json), EngineClient.Json)!;
        state.Settings.DeviceName = "DESKTOP-8QR3913"; state.OwnIp = "10.32.0.4";
        var network = new NetworkInfo
        {
            Id = "review-network",
            Name = "lknet-home",
            OwnerId = "owner",
            Ip = state.OwnIp,
            Status = "approved",
            Peers = [
            new(){Id="review-home",Name="and-home",Ip="10.32.0.2",Online=false},
            new(){Id="review-work",Name="and-work",Ip="10.32.0.3",Online=false},
            new(){Id="review-active",Name="and-work",Ip="10.32.0.5",Online=true,Measured=true,Reachable=true,RttMs=25}]
        };
        state.Networks = [network]; shell.VM.Apply(state); shell.Window.Left = 20; shell.Window.Top = 20;
        foreach (var theme in new[] { "dark", "light" }) foreach (double scale in new[] { 1.0, 1.75 })
        {
            Appearance.Apply(theme, true); shell.VM.RefreshAppearance(); var root = (FrameworkElement)shell.Window.Content; root.LayoutTransform = Transform.Identity; root.IsHitTestVisible = false; shell.Window.Width = 360; shell.Window.Height = 480;
            var model = shell.VM.Networks[0]; model.Selected = true; await Layout(); shell.Tree.UpdateLayout();
            var item = (TreeViewItem)shell.Tree.ItemContainerGenerator.ContainerFromItem(model);
            var header = (Border)item.Template.FindName("Highlight", item);
            Assert(header.Background is SolidColorBrush color && color.Color.A == 0, "network header has a filled selection band");
            Save(CaptureAtDpi(item, scale), Path.Combine(path, $"indicators-{theme}-{(int)(scale * 100)}.png"));
            Save(CaptureAtDpi(shell.Window, scale), Path.Combine(path, $"compact-{theme}-{(int)(scale * 100)}-network.png"));
            model.Selected = false; model.Children[2].Selected = true; await Layout();
            Save(CaptureAtDpi(shell.Window, scale), Path.Combine(path, $"compact-{theme}-{(int)(scale * 100)}-peer.png"));
            model.Children[2].Selected = false;
        }
    }
    static IEnumerable<T> Descendants<T>(DependencyObject root) where T : DependencyObject { for (int i = 0; i < VisualTreeHelper.GetChildrenCount(root); i++) { var child = VisualTreeHelper.GetChild(root, i); if (child is T item) yield return item; foreach (var nested in Descendants<T>(child)) yield return nested; } }
    static void Invalidate(DependencyObject root) { if (root is UIElement element) { element.InvalidateMeasure(); element.InvalidateArrange(); element.InvalidateVisual(); } for (int i = 0; i < VisualTreeHelper.GetChildrenCount(root); i++) Invalidate(VisualTreeHelper.GetChild(root, i)); }
    static void Assert(bool condition, string message) { if (!condition) throw new InvalidOperationException(message); }
    static async Task Layout() { await Application.Current.Dispatcher.InvokeAsync(() => { }, DispatcherPriority.ApplicationIdle); await Task.Delay(60); }
    static RenderTargetBitmap Capture(FrameworkElement element) { element.UpdateLayout(); var bitmap = new RenderTargetBitmap(Math.Max(1, (int)Math.Ceiling(element.ActualWidth)), Math.Max(1, (int)Math.Ceiling(element.ActualHeight)), 96, 96, PixelFormats.Pbgra32); bitmap.Render(element); return bitmap; }
    static RenderTargetBitmap CaptureAtDpi(FrameworkElement element, double scale)
    {
        element.UpdateLayout(); var image = new RenderTargetBitmap((int)Math.Ceiling(element.ActualWidth * scale), (int)Math.Ceiling(element.ActualHeight * scale), 96 * scale, 96 * scale, PixelFormats.Pbgra32); image.Render(element); return image;
    }
    static byte[] Pixels(BitmapSource source) { var pixels = new byte[source.PixelWidth * source.PixelHeight * 4]; source.CopyPixels(pixels, source.PixelWidth * 4, 0); return pixels; }
    static void Save(BitmapSource image, string path) { using var stream = File.Create(path); var encoder = new PngBitmapEncoder(); encoder.Frames.Add(BitmapFrame.Create(image)); encoder.Save(stream); }
}

using System.IO;
using System.Text.Json;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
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

    static void CheckConnectionNotices()
    {
        var notices = new MainShell.ConnectionNotices(true);
        var online = new PublicState { Connected = true, Wanted = true, Error = "background" };
        var retry = new PublicState { Wanted = true, Reconnecting = true, Error = "retry" };
        Assert(notices.Observe(online, 0) == null, "background error announced as a disconnect");
        Assert(notices.Observe(retry, 1000) == null && notices.Observe(online, 3000) == null,
            "brief recovery produced a pair of notifications");
        Assert(notices.Observe(retry, 4000) == null && notices.Observe(retry, 8999) == null &&
            notices.Observe(retry, 9000) == "Не в сети" && notices.Observe(retry, 9100) == null &&
            notices.Observe(online, 10000) == "В сети", "stable loss or recovery was not announced once");
        var revoked = new PublicState { Error = "revoked" };
        Assert(notices.Observe(revoked, 11000) == "Ошибка подключения" && notices.Observe(revoked, 12000) == null,
            "final refusal not reported once");
    }

    static async Task CheckDiagnostics(MainShell shell, string path)
    {
        Assert(shell.Preview && shell.Find<MenuItem>("DiagnosticsMenu").IsEnabled &&
            shell.Find<MenuItem>("LogMenu").IsEnabled, "diagnostic commands unavailable in offline preview");
        var l = new Locale();
        foreach (var language in new[] { "ru", "en" })
        {
            l.Apply(language);
            var dialog = MainShell.DiagnosticsDialog(l, new DateTime(2026, 1, 2, 3, 4, 5));
            Assert(dialog.FileName == "LinkLAN-client-20260102-030405.txt" && dialog.OverwritePrompt &&
                dialog.Filter.EndsWith("|*.txt") && dialog.Title.Contains(language == "en" ? "anonymized" : "обезличенную"),
                "diagnostic name, filter or localization changed");
        }
        string file = Path.Combine(path, $"renamed-{Guid.NewGuid():N}.TXT");
        try
        {
            await shell.WriteDiagnostics(file);
            var expected = System.Text.Encoding.UTF8.GetBytes($"LinkLAN {shell.VM.State.Version}\nOffline preview\n");
            Assert((await File.ReadAllBytesAsync(file)).SequenceEqual(expected), "preview diagnostics included live data");
        }
        finally { File.Delete(file); }
    }

    static void CheckNetworkActions(MainShell shell)
    {
        var vm = shell.VM;
        var peer = vm.Networks.Single(n => n.Id == vm.State.ActiveNetworkId).Children[1];
        CheckViewer(shell, peer);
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

    static string BundledViewer => Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ProgramFilesX86),
        "Radmin VPN", "Radmin.exe");

    static void CheckViewer(MainShell shell, NodeVM peer)
    {
        string x86 = Environment.GetFolderPath(Environment.SpecialFolder.ProgramFilesX86);
        string x64 = Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles);
        string standalone = Path.Combine(x64, "Radmin Viewer 3", "Radmin.exe");
        string[] labels = ["Полное управление", "Только просмотр", "Передача файлов"];
        var files = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
        MenuItem[] Commands() => shell.Context(peer, files.Contains).Items.OfType<MenuItem>()
            .Where(item => labels.Any(label => Equals(shell.VM.L[label], item.Header))).ToArray();

        // Simulate each installation without writing to Program Files or starting Viewer.
        Assert(Commands().Length == 0, "Viewer commands offered without an executable");
        foreach (var root in new[] { x86, x64 })
        foreach (string product in new[] { "Radmin Viewer 3", "Radmin VPN" })
        {
            string path = Path.Combine(root, product, "Radmin.exe");
            files.Add(path);
            Assert(MainShell.ViewerPath(files.Contains) == path, $"Viewer installation not detected in {path}");
            var commands = Commands();
            Assert(commands.Select(m => (string)m.Header).SequenceEqual(labels.Select(l => shell.VM.L[l])) &&
                commands.All(m => !m.IsEnabled), "Viewer menu missing or executable in preview");
            files.Clear();
        }
        files.UnionWith([BundledViewer, standalone]);
        Assert(MainShell.ViewerPath(files.Contains) == standalone && Commands().Length == 3, "Viewer precedence or duplicate menu");
        files.Remove(standalone);
        Assert(MainShell.ViewerPath(files.Contains) == BundledViewer, "bundled Viewer fallback failed");
        Assert(Commands()[0].FontWeight == FontWeights.Bold && MainShell.FullControl.Label == labels[0],
            "default action is not marked as full control");
        // The large fixture keeps duplicate names in preview-0 and uses preview-1 for live actions.
        var duplicate = shell.VM.Networks.Single(n => n.Id == "preview-0").Children[1];
        Assert(MainShell.UniqueViewerName(duplicate) == null && MainShell.UniqueViewerName(peer) == peer.Name,
            "ambiguous and unique names were not distinguished");
        Assert(!MainShell.ActivePeer(shell.VM, duplicate, duplicate.Ip, false),
            "an inactive network could launch Viewer");
        Assert(MainShell.ActivePeer(shell.VM, peer, peer.Ip, false) &&
            !MainShell.ActivePeer(shell.VM, peer, peer.Ip, true) &&
            !MainShell.ActivePeer(shell.VM, peer, "10.0.0.99", false), "viewer target guards failed");
        var actions = MainShell.ViewerModes.ToDictionary(a => a.Label, a => a.Arguments("10.32.0.5", 4899));
        var custom = MainShell.ViewerModes.ToDictionary(a => a.Label, a => a.Arguments("10.32.0.5", 5901));
        Assert(custom[labels[0]].SequenceEqual(["/connect:10.32.0.5:5901"]) &&
            custom[labels[1]].SequenceEqual(["/connect:10.32.0.5:5901", "/noinput"]) &&
            custom[labels[2]].SequenceEqual(["/connect:10.32.0.5:5901", "/file"]), "custom Viewer port lost");
        Assert(actions[labels[0]].SequenceEqual(["/connect:10.32.0.5"]) &&
            actions[labels[1]].SequenceEqual(["/connect:10.32.0.5", "/noinput"]) &&
            actions[labels[2]].SequenceEqual(["/connect:10.32.0.5", "/file"]), "Viewer mode or target changed");
    }

    public static async Task<int> Run(MainShell shell, string[] args)
    {
        int index = Array.IndexOf(args, "--validation-dir"); string path = index >= 0 && index + 1 < args.Length ? Path.GetFullPath(args[index + 1]) : Path.Combine(AppContext.BaseDirectory, "validation"); Directory.CreateDirectory(path); var results = new List<object>(); try
        {
            CheckBridgeArguments();
            shell.Window.Show(); await Layout(); Assert(shell.VM.Networks.Count == 50, "large fixture missing"); var first = shell.VM.Networks[0].Children[0]; Assert(shell.VM.Networks[0].Children[1].Name == shell.VM.Networks[0].Children[2].Name, "duplicate-name fixture missing");
            CheckNetworkActions(shell);
            CheckConnectionNotices();
            await CheckDiagnostics(shell, path);
            MouseChecks.Run(shell);
            ViewerBookChecks.Run();
            Assert(Near(shell.Window.ActualWidth, 324) && Near(shell.Window.ActualHeight, 434), "unexpected initial window size");
            Assert(shell.Window.MinWidth == 250 && shell.Window.MinHeight == 350, "unexpected minimum window size");
            var root = (FrameworkElement)shell.Window.Content;
            root.IsHitTestVisible = false; // Keep cursor hover out of the repaint comparison.
            foreach (string theme in new[] { "light", "dark" })
            foreach (double scale in new[] { 1.0, 1.25, 1.5, 1.75, 2.0 })
            foreach (int width in new[] { 250, 324, 440, 600 })
            {
                int height = width == 250 ? 350 : 434;
                Appearance.Apply(theme, true);
                shell.VM.RefreshAppearance();
                root.LayoutTransform = new ScaleTransform(scale, scale);
                shell.Window.Width = width * scale;
                shell.Window.Height = height * scale;
                await Layout();
                for (int n = 0; n < 8; n++) { shell.Window.Width = (width + 30 + n) * scale; await Layout(); shell.Window.Width = width * scale; await Layout(); }
                // Compare the retained frame after resizing with an explicit full repaint at
                // the same final geometry. Scroll extent estimation may legitimately
                // change after the first layout; it is not a stale-pixel artifact.
                await Layout(); var after = Capture(shell.Window);
                Invalidate(root); root.UpdateLayout(); await Layout(); var clean = Capture(shell.Window);
                Assert(after.PixelWidth == clean.PixelWidth && after.PixelHeight == clean.PixelHeight, "resize geometry drift");
                if (!Pixels(after).SequenceEqual(Pixels(clean))) { Save(after, Path.Combine(path, "resize-before.png")); Save(clean, Path.Combine(path, "resize-clean.png")); throw new InvalidOperationException("retained frame differs from full repaint at " + width + " / " + scale); }
                CheckMainLayout(shell);
                var name = $"main-{theme}-{width}-{(int)(scale * 100)}";
                Save(after, Path.Combine(path, name + ".png"));
                results.Add(new { name, passed = true, width, height, scale });
            }
            root.LayoutTransform = Transform.Identity;
            root.IsHitTestVisible = true;
            shell.Window.Width = 324;
            shell.Window.Height = 434;
            await Layout();
            shell.BeginRename(); await Layout(); Assert(shell.VM.Renaming && shell.Find<TextBox>("NameEditor").IsVisible, "inline editor did not open");
            string originalName = shell.VM.ComputerName; shell.VM.RenameDraft = "discarded"; shell.CancelRename(); Assert(shell.VM.ComputerName == originalName && !shell.VM.Renaming, "Escape changed device name");
            shell.BeginRename(); await Layout(); shell.VM.RenameDraft = ""; await shell.CommitRename(); Assert(shell.VM.Renaming && shell.VM.ComputerName == originalName, "empty name saved");
            shell.VM.RenameDraft = "Renamed preview"; bool connectedBefore = shell.VM.Connected; await shell.CommitRename(); Assert(!shell.VM.Renaming && shell.VM.ComputerName == "Renamed preview" && shell.VM.Connected == connectedBefore, "rename interrupted connection");
            shell.BeginRename(); await Layout(); Save(Capture(shell.Window), Path.Combine(path, "inline-rename.png")); shell.CancelRename();
            var properties = Dialogs.PropertiesWindow(shell, first);
            properties.Show();
            await Layout();
            Assert(Descendants<GroupBox>(properties).Count() == 4, "properties sections missing");
            var port = ById<TextBox>(properties, "ViewerPort");
            var hint = ById<TextBlock>(properties, "ViewerPortHint");
            Assert(port.Text == "" && hint.Text.Contains("4899"), "preview read a real address book");
            Save(Capture(properties), Path.Combine(path, "properties.png"));
            port.Text = "65536";
            Assert(!ById<Button>(properties, "SaveViewerPort").IsEnabled, "invalid port could be saved");
            properties.Close();
            var peer = shell.VM.Networks[0].Children[1];
            foreach (int number in new[] { 5901, 0 })
            {
                await shell.Engine.Call("viewer-port", new { networkId = peer.NetworkId, peerId = peer.Id, port = number });
                await shell.Refresh();
                Assert(peer.Peer?.ViewerPort == number && shell.VM.Networks[0].Children[2].Peer?.ViewerPort == 0,
                    "viewer port not preserved per device");
            }
            var tooltip = new ToolTip { Content = first.Tip, PlacementTarget = shell.Tree, IsOpen = true }; await Layout(); Save(Capture(tooltip), Path.Combine(path, "tooltip.png")); tooltip.IsOpen = false;
            ((FrameworkElement)shell.Window.Content).LayoutTransform = Transform.Identity; shell.Window.Width = 540; shell.Window.Height = 600; await shell.Patch(new { language = "en", theme = "light" }); Assert(shell.VM.L["Система"] == "System", "language did not apply"); Assert(ReferenceEquals(first, shell.VM.Networks[0].Children[0]), "refresh recreated peer rows"); await shell.Engine.Call("disconnect"); await shell.Refresh(); Assert(!shell.VM.Connected, "power off did not reach engine"); await shell.Engine.Call("connect", new { networkId = "preview-1" }); await shell.Refresh(); Assert(shell.VM.Connected, "power on did not reach engine"); await shell.Patch(new { language = "ru", theme = "light" });
            var legacy = new Preferences { Window = new WindowPosition { Width = 571, Height = 480 } };
            Assert(LayoutPolicy.RestoreWidth(legacy) == 324 && LayoutPolicy.RestoreHeight(legacy) == 480, "legacy window migration changed");
            foreach (int saved in new[] { 250, 420 })
            {
                // Exercise the real Go settings validation against the in-memory preview profile.
                await shell.Engine.Call("settings", new { window = new WindowPosition { Width = saved, Height = 350 } });
                var preferences = (await shell.Engine.State()).Settings;
                Assert(LayoutPolicy.RestoreWidth(preferences) == saved && LayoutPolicy.RestoreHeight(preferences) == 350,
                    "user resize was overwritten");
            }
            await ReviewDialogs(shell, path);
            await CompactReview(shell, path);
            await shell.Engine.Call("shutdown"); await Task.Delay(200); var clock = System.Diagnostics.Stopwatch.StartNew(); bool stopped = false; try { await shell.Engine.State().WaitAsync(TimeSpan.FromSeconds(3)); } catch (IOException) { stopped = true; }
            Assert(stopped && clock.Elapsed.TotalSeconds < 2, "worker exit left a pending UI request");
            File.WriteAllText(Path.Combine(path, "wpf-check.json"), JsonSerializer.Serialize(new { passed = true, framework = "WPF", cases = results, duplicateNames = true, stableRows = true, enginePower = true, viewerMenu = true, viewerPorts = true, mouseActions = true }, new JsonSerializerOptions { WriteIndented = true })); return 0;
        }
        catch (Exception e) { File.WriteAllText(Path.Combine(path, "wpf-check.json"), JsonSerializer.Serialize(new { passed = false, error = e.ToString(), cases = results }, new JsonSerializerOptions { WriteIndented = true })); return 1; }
    }
    static bool Near(double actual, double expected) => Math.Abs(actual - expected) <= 1;
    static T ById<T>(DependencyObject root, string id) where T : FrameworkElement =>
        Descendants<T>(root).FirstOrDefault(t => AutomationProperties.GetAutomationId(t) == id)
            ?? throw new InvalidOperationException($"Missing control: {id}");

    static void CheckMainLayout(MainShell shell, string? expectedAddress = null)
    {
        var power = shell.Find<Button>("PowerButton");
        var card = shell.Find<Border>("ComputerCard");
        var wordmark = shell.Find<FrameworkElement>("Wordmark");
        Assert(Near(shell.Find<Grid>("RootLayout").RowDefinitions[0].ActualHeight, 32), "unexpected caption height");
        Assert(wordmark.IsVisible && wordmark.ActualWidth > 0 && wordmark.ActualHeight <= 33, "missing or oversized wordmark");
        Assert(Near(power.ActualWidth, 62) && Near(power.ActualHeight, 62), "power circle stretched");
        Assert(card.IsVisible && power.TranslatePoint(new Point(0, power.ActualHeight), card).Y <= card.ActualHeight + 1, "power clipped by computer card");

        var ips = Descendants<TextBlock>(shell.Tree).Where(t => t.IsVisible && AutomationProperties.GetAutomationId(t) == "PeerIp").ToArray();
        Assert(ips.Length > 0, "no IP cells rendered");
        if (expectedAddress != null) Assert(ips.Any(ip => ip.Text == expectedAddress), "long IPv4 fixture missing");
        double? left = null;
        foreach (var ip in ips)
        {
            var row = (Grid)VisualTreeHelper.GetParent(ip);
            var column = row.ColumnDefinitions[Grid.GetColumn(ip)];
            var name = ById<TextBlock>(row, "PeerName");
            Assert(Near(row.ActualHeight, 20), "peer row height differs from reference");
            Assert(name.FontSize == 11 && ip.FontSize == 11 && name.FontFamily.Source == "Tahoma" && ip.FontFamily.Source == "Tahoma", "peer typography changed");
            Assert(ip.HorizontalAlignment == HorizontalAlignment.Left && !string.IsNullOrEmpty(column.SharedSizeGroup) &&
                column.MinWidth >= 85 && column.ActualWidth >= column.MinWidth - 1, "IP column is not shared or is too narrow");
            double x = ip.TranslatePoint(new Point(), shell.Tree).X;
            left ??= x;
            Assert(Near(x, left.Value), "IP addresses have different left edges");
            Assert(name.ActualWidth > 0 && name.TranslatePoint(new Point(name.ActualWidth, 0), shell.Tree).X <= x + 1, "peer name overlaps its IP");
            var text = new FormattedText(ip.Text, System.Globalization.CultureInfo.InvariantCulture, FlowDirection.LeftToRight,
                new Typeface(ip.FontFamily, ip.FontStyle, ip.FontWeight, ip.FontStretch), ip.FontSize, ip.Foreground,
                null, TextOptions.GetTextFormattingMode(ip), VisualTreeHelper.GetDpi(ip).PixelsPerDip);
            Assert(ip.Text.Count(c => c == '.') == 3 && text.Width <= ip.ActualWidth + 1 && ip.ActualWidth <= column.ActualWidth + 1,
                $"IPv4 does not fit: {ip.Text}");
            Assert(ip.TranslatePoint(new Point(ip.ActualWidth, 0), shell.Window).X <= shell.Window.ActualWidth + 1, "IP outside window");

            var icon = ById<Canvas>(row, "PeerSignal");
            var cross = icon.Children.OfType<System.Windows.Shapes.Path>().Single();
            var bars = icon.Children.OfType<System.Windows.Shapes.Rectangle>().ToArray();
            var online = ((NodeVM)icon.DataContext).Online;
            Assert(Near(icon.ActualWidth, 17) && bars.Length == 4, "signal geometry changed");
            Assert(online || cross.Data.Bounds.Right + cross.StrokeThickness / 2 + 1 <= Canvas.GetLeft(bars[1]), "offline cross overlaps signal bars");
            Assert((cross.Visibility == Visibility.Visible) == !online && (bars[0].Visibility == Visibility.Visible) == online &&
                bars.Skip(1).All(bar => bar.Visibility == Visibility.Visible), "signal bars do not match presence");
        }
    }

    static async Task ReviewOptions(MainShell shell, string path, string theme)
    {
        var book = ViewerOptions.BookWindow(shell, shell.Window);
        book.Show();
        await Layout();
        Assert(ById<TextBox>(book, "ViewerBookPath").Text == @"%APPDATA%\Radmin\radmin.rpb", "wrong address book path");
        Save(Capture(book), Path.Combine(path, $"viewer-book-{theme}.png"));
        book.Close();

        var proxy = ClientOptions.ProxyWindow(shell, shell.Window);
        proxy.Show();
        await Layout();
        var toggle = ById<CheckBox>(proxy, "ProxyEnabled");
        var address = ById<TextBox>(proxy, "ProxyHost");
        Assert(toggle.IsChecked != true && !address.IsEnabled, "custom proxy enabled by default");
        toggle.IsChecked = true;
        Assert(address.IsEnabled && ById<PasswordBox>(proxy, "ProxyPassword").Password.Length == 0,
            "proxy edit disabled or exposed a saved password");
        address.Text = "proxy.example";
        await Layout();
        Save(Capture(proxy), Path.Combine(path, $"proxy-{theme}.png"));
        proxy.Close();

        var network = shell.VM.Networks[0].Network;
        foreach (bool changePassword in new[] { false, true })
        {
            var editor = ClientOptions.NetworkEditor(shell, network, changePassword);
            editor.Show();
            await Layout();
            if (changePassword)
            {
                Assert(ById<PasswordBox>(editor, "NewPassword").IsVisible &&
                    ById<PasswordBox>(editor, "ConfirmNewPassword").IsVisible, "password confirmation missing");
            }
            else Assert(ById<TextBox>(editor, "NetworkNewName").Text == network.Name, "wrong network in rename dialog");
            Save(Capture(editor), Path.Combine(path, (changePassword ? "password-" : "rename-") + theme + ".png"));
            editor.Close();
        }
    }

    static async Task ReviewDialogs(MainShell shell, string path)
    {
        foreach (var theme in new[] { "light", "dark" })
        {
            await shell.Patch(new { theme });
            await Layout();
            int index = 0;
            foreach (MenuItem item in shell.Find<Menu>("TopMenu").Items)
            {
                var popup = item.Template.FindName("PART_Popup", item) as Popup;
                if (popup != null) popup.PopupAnimation = PopupAnimation.None;
                item.IsSubmenuOpen = true;
                await Layout();
                if (popup?.Child is FrameworkElement panel && panel.ActualWidth > 0)
                    Save(Capture(panel), Path.Combine(path, $"menu-{theme}-{index}.png"));
                item.IsSubmenuOpen = false;
                index++;
            }
            foreach (var node in new[] { shell.VM.Networks[0], shell.VM.Networks[0].Children[0] })
            {
                var context = shell.Context(node, _ => false);
                context.PlacementTarget = shell.Tree;
                context.IsOpen = true;
                await Layout();
                string kind = node.IsNetwork ? "network" : "peer";
                var image = Capture(context);
                Save(image, Path.Combine(path, $"{kind}-menu-{theme}.png"));
                if (theme == "light") Save(image, Path.Combine(path, $"{kind}-menu.png"));
                context.IsOpen = false;
                if (!node.IsNetwork)
                {
                    var withViewer = shell.Context(node, file => file == BundledViewer);
                    withViewer.PlacementTarget = shell.Tree;
                    withViewer.IsOpen = true;
                    await Layout();
                    Save(Capture(withViewer), Path.Combine(path, $"peer-menu-viewer-{theme}.png"));
                    withViewer.IsOpen = false;
                }
            }

            await ReviewOptions(shell, path, theme);
            var about = Dialogs.AboutWindow(shell);
            about.Show();
            await Layout();
            Save(Capture(about), Path.Combine(path, $"about-{theme}.png"));
            about.Close();

            var settings = Dialogs.Settings(shell);
            // Keep the runner's mouse position from highlighting an unrelated page.
            ((FrameworkElement)settings.Content).IsHitTestVisible = false;
            settings.Show();
            await Layout();
            var nav = ById<ListBox>(settings, "SettingsNav");
            Assert(nav.Items.Count == 6 && ById<Button>(settings, "DialogClose").IsVisible, "incomplete settings window");
            for (int page = 0; page < nav.Items.Count; page++)
            {
                nav.SelectedIndex = page;
                await Layout();
                Assert(ById<Panel>(settings, "SettingsPage").Children.Count > 0, $"empty settings page {page}");
                var image = Capture((FrameworkElement)settings.Content);
                Save(image, Path.Combine(path, $"settings-{theme}-{page}.png"));
                if (theme == "light") Save(image, Path.Combine(path, $"settings-{page}.png"));
            }
            settings.Close();

            foreach (bool create in new[] { true, false })
            {
                var dialog = Dialogs.NetworkWindow(shell, create);
                dialog.Show();
                await Layout();
                var name = ById<TextBox>(dialog, "NetworkName");
                var password = ById<PasswordBox>(dialog, "NetworkPassword");
                var mode = ById<ToggleButton>(dialog, "NetworkInviteMode");
                var submit = ById<Button>(dialog, "NetworkSubmit");
                Assert(name.IsVisible && password.IsVisible && !submit.IsEnabled &&
                    ById<Button>(dialog, "NetworkCancel").IsVisible && ById<Button>(dialog, "DialogClose").IsVisible, "invalid initial network form");
                string kind = create ? "create" : "join";
                Save(Capture(dialog), Path.Combine(path, $"{kind}-{theme}.png"));
                name.Text = "lknet-home";
                mode.IsChecked = true;
                await Layout();
                if (create)
                    Assert(name.IsEnabled && submit.IsEnabled && !password.IsEnabled && !ById<PasswordBox>(dialog, "NetworkConfirmation").IsEnabled, "invite-only creation needs a password");
                else
                {
                    var invite = ById<TextBox>(dialog, "NetworkInviteCode");
                    Assert(invite.IsVisible && invite.IsEnabled && !password.IsVisible && !name.IsVisible && !submit.IsEnabled, "join modes overlap");
                    invite.Text = "preview-code";
                    Assert(submit.IsEnabled, "invitation cannot be submitted");
                }
                await Layout();
                Save(Capture(dialog), Path.Combine(path, $"{kind}-{theme}-invite.png"));
                await ReviewGames(dialog, create, theme, path);
                dialog.Close();
            }
        }
    }

    static async Task ReviewGames(Window dialog, bool create, string theme, string path)
    {
        var password = ById<RadioButton>(dialog, "NetworkPasswordMode");
        var invite = ById<RadioButton>(dialog, "NetworkInviteMode");
        var game = ById<RadioButton>(dialog, "NetworkGameMode");
        var submit = ById<Button>(dialog, "NetworkSubmit");
        var name = ById<TextBox>(dialog, "NetworkName");
        var secret = ById<PasswordBox>(dialog, "NetworkPassword");
        double width = dialog.ActualWidth;
        Assert(game.IsVisible && game.ActualWidth > 0 &&
            game.TranslatePoint(new Point(game.ActualWidth, 0), dialog).X <= width &&
            Near(game.TranslatePoint(new Point(), dialog).Y, password.TranslatePoint(new Point(), dialog).Y),
            "network tabs wrap or clip");
        game.IsChecked = true;
        await Layout();
        Assert(invite.IsChecked == false && password.IsChecked == false && !secret.IsVisible && !submit.IsEnabled,
            "gaming mode submitted a previous tab's credentials");
        if (create)
        {
            var consent = ById<CheckBox>(dialog, "GamePublish");
            Assert(name.IsVisible && consent.IsVisible && consent.IsChecked != true, "gaming publication defaults to enabled");
            consent.IsChecked = true;
            Assert(submit.IsEnabled, "gaming network cannot be created after consent");
            name.Text = " ";
            Assert(!submit.IsEnabled, "blank gaming name accepted");
            name.Text = "LinkLAN Arena";
            await Layout();
            Save(Capture(dialog), Path.Combine(path, $"create-{theme}-game.png"));
            invite.IsChecked = true;
            game.IsChecked = true;
            Assert(consent.IsChecked == false && !submit.IsEnabled, "publication consent persisted across modes");
        }
        else
        {
            var list = ById<ListBox>(dialog, "GameList");
            var search = ById<TextBox>(dialog, "GameSearch");
            var refresh = ById<Button>(dialog, "GameRefresh");
            var status = ById<TextBlock>(dialog, "GameStatus");
            async Task Results(int count)
            {
                var timer = System.Diagnostics.Stopwatch.StartNew();
                while (!refresh.IsEnabled && timer.Elapsed < TimeSpan.FromSeconds(5)) await Task.Delay(25);
                await Layout();
                Assert(refresh.IsEnabled && list.Items.Count == count && (count == 0) == (status.Text.Length > 0),
                    $"unexpected games for '{search.Text}': {list.Items.Count}, {status.Text}");
            }
            await Results(2);
            var code = ById<TextBox>(dialog, "NetworkInviteCode");
            Assert(!name.IsVisible && !code.IsVisible, $"private form still visible: name={name.IsVisible}, code={code.IsVisible}");
            Assert(search.IsVisible && list.IsVisible, $"game directory hidden: search={search.IsVisible}, list={list.IsVisible}");
            Assert(Near(dialog.ActualWidth, 490) && dialog.ActualWidth > width,
                $"unexpected directory width: initial={width}, now={dialog.ActualWidth}, frame={((FrameworkElement)dialog.Content).ActualWidth}");
            Assert(Descendants<TextBlock>(list).Any(t => t.Text == "7/32"), "game member count missing");
            list.SelectedIndex = 0;
            Assert(submit.IsEnabled, "cannot request membership in selected game");
            await Layout();
            Save(Capture(dialog), Path.Combine(path, $"join-{theme}-game.png"));
            search.Text = "Club";
            Assert(!submit.IsEnabled && list.SelectedIndex == -1, "stale game can be joined during search");
            search.Text = "aReNa";
            await Results(1);
            Assert(list.Items[0].ToString() == "LinkLAN Arena", "game search ignored the latest query");
            search.Text = "missing-game";
            await Results(0);
            search.Clear();
            await Results(2);
            list.SelectedIndex = 0;
            refresh.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            await Results(2);
            Assert(!submit.IsEnabled && list.SelectedIndex == -1, "refresh retained a stale game selection");
            search.Text = "Club"; // Leave this tab with a delayed search pending.
        }
        password.IsChecked = true;
        await Layout();
        Assert(name.IsVisible && secret.IsVisible && secret.IsEnabled && Near(dialog.ActualWidth, width),
            "password form did not recover after gaming mode");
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
            new(){Id="review-active",Name="and-work",Ip="10.32.0.5",Online=true,Measured=true,Reachable=true,RttMs=25},
            new(){Id="review-office",Name="office",Ip="10.32.0.6",Online=true,Measured=true,Reachable=true,RttMs=95}]
        };
        state.Networks = [network];
        state.ActiveNetworkId = network.Id;
        shell.Window.Left = 20;
        shell.Window.Top = 20;
        ((FrameworkElement)shell.Window.Content).IsHitTestVisible = false;
        foreach (var theme in new[] { "dark", "light" })
        {
            Appearance.Apply(theme, true);
            shell.Window.Width = 324;
            shell.Window.Height = 434;
            shell.VM.Apply(state);
            shell.VM.RefreshAppearance();
            var model = shell.VM.Networks[0];
            foreach (double scale in new[] { 1.0, 1.75 })
            {
                string prefix = $"compact-{theme}-{(int)(scale * 100)}";
                model.Selected = false;
                foreach (var child in model.Children) child.Selected = false;
                await Layout();
                CheckMainLayout(shell);
                var item = (TreeViewItem)shell.Tree.ItemContainerGenerator.ContainerFromItem(model);
                Save(CaptureAtDpi(item, scale), Path.Combine(path, $"indicators-{theme}-{(int)(scale * 100)}.png"));
                Save(CaptureAtDpi(shell.Window, scale), Path.Combine(path, prefix + "-neutral.png"));
                model.Selected = true;
                await Layout();
                Save(CaptureAtDpi(shell.Window, scale), Path.Combine(path, prefix + "-network.png"));
                model.Selected = false;
                model.Children[2].Selected = true;
                await Layout();
                Save(CaptureAtDpi(shell.Window, scale), Path.Combine(path, prefix + "-peer.png"));
                model.Children[2].Selected = false;
            }

            const string address = "255.255.255.254";
            network.Peers.Add(new PeerInfo { Id = "review-long", Name = "Компьютер с очень длинным именем", Ip = address });
            shell.Window.Width = 250;
            shell.Window.Height = 350;
            shell.VM.Apply(state);
            await Layout();
            CheckMainLayout(shell, address);
            Save(Capture(shell.Window), Path.Combine(path, $"compact-{theme}-250.png"));
            network.Peers.RemoveAt(network.Peers.Count - 1);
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

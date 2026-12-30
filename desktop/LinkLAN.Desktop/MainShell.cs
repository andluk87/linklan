using System.Diagnostics;
using System.IO;
using System.Text;
using System.Text.Json;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Markup;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Threading;
using Microsoft.Win32;

namespace LinkLAN.Desktop;

public sealed class MainShell
{
    public Window Window { get; }
    public MainVM VM { get; } = new(); public EngineClient Engine { get; }
    public CancellationTokenSource Lifetime { get; } = new(); public bool Exiting { get; private set; }
    public bool Preview { get; }
    public TreeView Tree => Find<TreeView>("NetworkTree");
    readonly string[] args; readonly DispatcherTimer poll = new() { Interval = TimeSpan.FromSeconds(2) }, save = new() { Interval = TimeSpan.FromMilliseconds(500) }; NativeTray? tray; bool polling, ready, saving; DateTime lastNotice = DateTime.MinValue; Window? settings;
    ConnectionNotices notices = new(false);
    public T Find<T>(string name) where T : FrameworkElement => (T)Window.FindName(name);
    public MainShell(EngineClient engine, string[] args, bool preview)
    {
        Engine = engine; this.args = args; Preview = preview; Window = (Window)XamlReader.Parse(Resource.Text("MainWindow.xaml")); Window.DataContext = VM;
        using (var stream = Resource.Open("logo.png")) { var image = new BitmapImage(); image.BeginInit(); image.CacheOption = BitmapCacheOption.OnLoad; image.StreamSource = stream; image.EndInit(); image.Freeze(); Find<Image>("BrandImage").Source = image; Window.Icon = image; }
        Find<Button>("CloseButton").Click += (_, _) => Window.Close(); Find<Button>("MinimizeButton").Click += (_, _) => Hide(); Find<Button>("PowerButton").Click += async (_, _) => await Power(); Find<Button>("StatusButton").Click += (_, _) => { if (VM.HasError) Dialog.Message(this, VM.L["Ошибка подключения"], VM.State.Error); }; Find<Button>("OwnIpButton").Click += (_, _) => Copy(VM.State.OwnIp);
        Menu("SettingsMenu", () => OpenSettings()); Menu("ChangeNameMenu", BeginRename); Menu("FirewallMenu", async () => { if (Dialog.Confirm(this, VM.L["Исключения брандмауэра…"], VM.L["Разрешить LinkLAN в брандмауэре Windows?"])) await Run("firewall"); }); Menu("AdminMenu", Admin); Menu("ExitMenu", async () => await Quit()); Menu("CreateMenu", () => Dialogs.Network(this, true)); Menu("JoinMenu", () => Dialogs.Network(this, false));
        Menu("DocsMenu", Help);
        Menu("SupportMenu", () => Open(ProjectUrl + "/issues"));
        Menu("UpdatesMenu", async () => await CheckUpdates(true));
        Menu("AboutMenu", () => Dialogs.AboutWindow(this).ShowDialog());
        Menu("LogMenu", () =>
        {
            if (!Preview)
            {
                string path = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), "LinkLAN", "client.log");
                if (File.Exists(path)) { Open(path); return; }
            }
            Dialog.Message(this, VM.L["Просмотреть журнал"], VM.L["Журнал пока пуст."]);
        });
        Menu("DiagnosticsMenu", async () => await SaveDiagnostics());
        Find<TextBlock>("ComputerNameText").MouseLeftButtonDown += (_, e) => { if (e.ClickCount == 2) { BeginRename(); e.Handled = true; } };
        Find<TextBox>("NameEditor").LostKeyboardFocus += async (_, _) => { if (VM.Renaming && !renamingBusy) await CommitRename(); };
        Tree.SelectedItemChanged += (_, e) => VM.SelectedNode = e.NewValue as NodeVM;
        Tree.PreviewMouseDown += (_, e) =>
        {
            var press = PressTreeRow(e.OriginalSource, e.ChangedButton, e.ClickCount);
            if (press.Handled) e.Handled = true;
            if (press.Activate is { } node) PeerDoubleClick(node);
        };
        Tree.ContextMenu = new ContextMenu();
        Tree.ContextMenuOpening += (_, e) =>
        {
            var node = e.CursorLeft == -1 ? VM.SelectedNode : NodeAt(e.OriginalSource);
            if (node == null) { e.Handled = true; return; }
            Tree.ContextMenu = Context(node);
        };
        Window.PreviewKeyDown += Shortcut;
        Window.Closing += (_, e) =>
        {
            if (Exiting) return;
            e.Cancel = true;
            if (Preview) Window.Dispatcher.BeginInvoke(() => { _ = Quit(); });
            else Hide();
        }; Window.StateChanged += (_, _) => { if (Window.WindowState == WindowState.Minimized) Hide(); }; Window.SizeChanged += (_, _) => QueueSave(); Window.LocationChanged += (_, _) => QueueSave(); VM.ExpansionChanged += (_, _) => QueueSave();
        poll.Tick += async (_, _) => await Refresh(); save.Tick += async (_, _) => { save.Stop(); await SaveWindow(); }; SystemEvents.UserPreferenceChanged += ThemeChanged;
    }
    internal const string ProjectUrl = "https://github.com/andluk87/linklan";

    internal static SaveFileDialog DiagnosticsDialog(Locale l, DateTime now) => new()
    {
        Title = l["Сохранить обезличенную диагностику"],
        FileName = FormattableString.Invariant($"LinkLAN-client-{now:yyyyMMdd-HHmmss}.txt"),
        Filter = l["Текстовые файлы (*.txt)"] + "|*.txt",
        DefaultExt = ".txt", AddExtension = true, OverwritePrompt = true
    };

    internal async Task WriteDiagnostics(string path)
    {
        if (!string.Equals(Path.GetExtension(path), ".txt", StringComparison.OrdinalIgnoreCase))
            throw new InvalidDataException();
        // Only the engine's filtered report is suitable for sharing.
        var report = (await Engine.Call("diagnostics")).GetString();
        if (string.IsNullOrWhiteSpace(report)) throw new InvalidDataException();
        await File.WriteAllTextAsync(path, report, new UTF8Encoding(false), Lifetime.Token);
    }

    async Task SaveDiagnostics()
    {
        var item = Find<MenuItem>("DiagnosticsMenu");
        item.IsEnabled = false;
        var l = VM.L;
        try
        {
            var dialog = DiagnosticsDialog(l, DateTime.UtcNow);
            if (dialog.ShowDialog(Window) != true) return;
            await WriteDiagnostics(dialog.FileName);
            if (!Exiting) Dialog.Message(this, l["Сохранить обезличенную диагностику"],
                l["Обезличенный отчёт сохранён. LinkLAN никуда его не отправлял."]);
        }
        catch (Exception)
        {
            if (!Exiting) Dialog.Message(this, l["Сохранить обезличенную диагностику"],
                l["Не удалось сохранить диагностику. Выберите доступную папку и имя файла с расширением .txt."]);
        }
        finally { item.IsEnabled = true; }
    }
    DateTime nextUpdateCheck = DateTime.MinValue;
    string notifiedVersion = "";
    bool checking;
    async Task CheckUpdates(bool interactive)
    {
        if (checking || Exiting || (!interactive && (Preview || !VM.Settings.CheckUpdates || DateTime.UtcNow < nextUpdateCheck))) return;
        checking = true;
        nextUpdateCheck = DateTime.UtcNow.AddDays(1);
        var item = Find<MenuItem>("UpdatesMenu");
        item.IsEnabled = false;
        var l = VM.L;
        try
        {
            var result = await Engine.Call("check-updates");
            if (Exiting) return;
            var version = result.GetProperty("version").GetString();
            if (result.GetProperty("newer").GetBoolean())
            {
                var message = string.Format(l["Доступна версия LinkLAN {0}"], version);
                if (interactive)
                {
                    if (Dialog.Confirm(this, l["Обновления"], message + ". " + l["Открыть страницу загрузки?"]))
                        Open(ProjectUrl + "/releases/latest");
                }
                else if (VM.Settings.CheckUpdates && notifiedVersion != version)
                {
                    tray?.Notify(l["Обновления"], message, VM.Settings);
                    notifiedVersion = version ?? "";
                }
            }
            else if (interactive) Dialog.Message(this, l["Обновления"], l["У вас последняя версия LinkLAN."] + "  " + VM.State.Version);
        }
        catch (Exception)
        {
            if (interactive && !Exiting && Dialog.Confirm(this, l["Обновления"], l["Не удалось проверить обновления"] + ". " + l["Открыть страницу загрузки?"]))
                Open(ProjectUrl + "/releases/latest");
        }
        finally { item.IsEnabled = true; checking = false; }
    }

    void Help() => Open(ProjectUrl + "#readme");

    void Shortcut(object sender, KeyEventArgs e)
    {
        if (VM.Renaming)
        {
            if (e.Key == Key.Escape) { CancelRename(); e.Handled = true; }
            else if (e.Key == Key.Enter) { _ = CommitRename(); e.Handled = true; }
            return;
        }
        // A popup must consume Escape before the window can be sent to the tray.
        if (Find<Menu>("TopMenu").IsKeyboardFocusWithin || Tree.ContextMenu?.IsOpen == true) return;
        if (e.IsRepeat) return;
        if (e.Key == Key.OemPlus && Keyboard.Modifiers == ModifierKeys.Shift)
        {
            e.Handled = true;
            Dialogs.Network(this, false);
            return;
        }
        if (Keyboard.Modifiers != ModifierKeys.None) return;
        e.Handled = true;
        switch (e.Key)
        {
            case Key.F1: Help(); break;
            case Key.F2: BeginRename(); break;
            case Key.Insert: Dialogs.Network(this, true); break;
            case Key.Add: Dialogs.Network(this, false); break;
            case Key.Escape: Hide(); break;
            default: e.Handled = false; break;
        }
    }

    bool renamingBusy;
    public void BeginRename() { if (renamingBusy || Exiting) return; VM.RenameDraft = VM.ComputerName; VM.Renaming = true; var field = Find<TextBox>("NameEditor"); field.ToolTip = null; Window.Dispatcher.BeginInvoke(() => { if (VM.Renaming) { field.Focus(); field.SelectAll(); } }, DispatcherPriority.ApplicationIdle); }
    public void CancelRename() { if (renamingBusy) return; VM.Renaming = false; VM.RenameDraft = VM.ComputerName; }
    public async Task CommitRename() { if (!VM.Renaming || renamingBusy) return; string value = VM.RenameDraft.Trim(); if (value == VM.ComputerName) { CancelRename(); return; } var field = Find<TextBox>("NameEditor"); if (value.Length == 0 || System.Text.Encoding.UTF8.GetByteCount(value) > 64) { field.ToolTip = VM.L["Имя компьютера: 1–64 байта"]; field.Focus(); return; } renamingBusy = true; field.IsReadOnly = true; try { await Engine.Call("rename", new { deviceName = value }); VM.Apply(await Engine.State()); VM.Renaming = false; } catch (Exception error) { field.ToolTip = error.Message; field.Focus(); } finally { renamingBusy = false; field.IsReadOnly = false; } }
    void Menu(string name, Action action) => Find<MenuItem>(name).Click += (_, _) => action();
    public async Task Initialize() { await Refresh(true); var p = VM.Settings; Appearance.Apply(p.Theme, true); VM.RefreshAppearance(); Window.Width = LayoutPolicy.RestoreWidth(p); Window.Height = LayoutPolicy.RestoreHeight(p); if (p.WindowDip && p.Window.Positioned) { var area = SystemParameters.VirtualScreenWidth; double x = p.Window.X, y = p.Window.Y; if (x + Window.Width > SystemParameters.VirtualScreenLeft && x < SystemParameters.VirtualScreenLeft + area && y + 32 > SystemParameters.VirtualScreenTop && y < SystemParameters.VirtualScreenTop + SystemParameters.VirtualScreenHeight) { Window.Left = x; Window.Top = y; Window.WindowStartupLocation = WindowStartupLocation.Manual; } else Window.WindowStartupLocation = WindowStartupLocation.CenterScreen; } else Window.WindowStartupLocation = WindowStartupLocation.CenterScreen; ready = true; notices = new(VM.Connected); }
    public void Start() { Window.Show(); if (!Preview) { tray = new NativeTray(Window, Restore, () => TrayMenu(), async () => await Quit()); if (tray.Available && !args.Contains("--show") && VM.Settings.Server != "" && (args.Contains("--start-in-tray") || VM.Settings.StartInTray)) Window.Hide(); } poll.Start(); if (!Preview && VM.Settings.Server == "") OpenSettings(4); }
    public void Restore() { Window.Show(); Window.ShowInTaskbar = true; Window.WindowState = WindowState.Normal; Window.Activate(); }
    public void Hide() { if (Preview || tray?.Available != true) { Window.WindowState = WindowState.Minimized; return; } Window.Hide(); Window.ShowInTaskbar = false; }
    public async Task Quit() { if (Exiting) return; Exiting = true; Window.IsEnabled = false; poll.Stop(); save.Stop(); await SaveWindow(); Lifetime.Cancel(); SystemEvents.UserPreferenceChanged -= ThemeChanged; tray?.Dispose(); settings?.Close(); await Engine.DisposeAsync(); Window.Close(); Application.Current.Shutdown(); }
    public async Task Refresh(bool initial = false)
    {
        if (polling || Exiting) return;
        polling = true;
        try
        {
            var state = await Engine.State();
            var previous = VM.State;
            if (state.Revision < previous.Revision) return;
            VM.Apply(state);
            if (Appearance.Apply(state.Settings.Theme)) VM.RefreshAppearance();
            if (ready && !Preview)
            {
                if (notices.Observe(state, Environment.TickCount64) is { } title)
                    Notify(VM.L[title], title == "Ошибка подключения" ? VM.L[state.Error] : VM.ComputerName + " · " + VM.OwnIp,
                        transition: true);
                if (MembershipChange(previous, state) is { } notice)
                    Notify(VM.L[notice.Title], notice.Message);
                if (state.Settings.CheckUpdates && DateTime.UtcNow >= nextUpdateCheck) _ = CheckUpdates(false);
            }
            tray?.Update(VM.Badge);
        }
        catch (Exception e)
        {
            if (initial) throw;
            if (Exiting) return;
            poll.Stop();
            Dialog.Message(this, VM.L["Ошибка запуска"], e.Message);
            await Quit();
        }
        finally { polling = false; }
    }

    internal static (string Title, string Message)? MembershipChange(PublicState previous, PublicState current)
    {
        if (previous.Revision >= current.Revision || !previous.ApiReady || previous.DeviceId != current.DeviceId ||
            previous.Settings.Server != current.Settings.Server) return null;
        foreach (var network in current.Networks)
        {
            var old = previous.Networks.FirstOrDefault(n => n.Id == network.Id);
            if (old == null) continue;
            if (old.Status == "pending" && network.CanConnect)
                return ("Заявка одобрена", network.Name);
            if (network.OwnerId != current.UserId || !network.CanConnect) continue;
            var request = network.Peers.FirstOrDefault(p => p.Status == "pending" &&
                !old.Peers.Any(o => o.Status == "pending" && o.Id == p.Id));
            if (request != null) return ("Новая заявка в сеть", network.Name + " · " + request.Name);
        }
        return null;
    }

    internal sealed class ConnectionNotices(bool online)
    {
        long? offlineSince;
        string reportedError = "";

        public string? Observe(PublicState state, long now)
        {
            // Ignore brief automatic retries. Manual disconnects and revoked
            // access still take effect immediately.
            if (online && !state.Connected && state.Wanted)
            {
                offlineSince ??= now;
                if (now - offlineSince.Value < 5000) return null;
            }
            offlineSince = null;
            bool changed = state.Connected != online;
            online = state.Connected;
            string error = online || state.Wanted ? "" : state.Error;
            bool newError = error != "" && error != reportedError;
            reportedError = error;
            if (newError) return "Ошибка подключения";
            if (!changed) return null;
            return online ? "В сети" : "Не в сети";
        }
    }

    void Notify(string title, string message, bool transition = false)
    {
        // A recovery must reach the tray even just after an offline notice.
        if (!transition && (DateTime.UtcNow - lastNotice).TotalSeconds < 30) return;
        lastNotice = DateTime.UtcNow;
        tray?.Notify(title, message, VM.Settings);
    }
    void ThemeChanged(object sender, UserPreferenceChangedEventArgs e) { if (Exiting) return; Window.Dispatcher.BeginInvoke(() => { if (Appearance.Apply(VM.Settings.Theme)) VM.RefreshAppearance(); }); }
    public async Task<JsonElement?> Run(string method, object? parameters = null) { try { var result = await Engine.Call(method, parameters); await Refresh(); return result; } catch (Exception e) { Dialog.Message(this, VM.L["Ошибка"], VM.L[e.Message]); return null; } }
    public async Task Patch(object patch) { await Engine.Call("settings", patch); await Refresh(); }
    public async Task Power()
    {
        if (VM.State.Wanted || VM.Connected) { await Run("disconnect"); return; }
        if (!VM.State.ApiReady) { OpenSettings(4); return; }
        var n = VM.SelectedNode?.Network ?? VM.State.Networks.FirstOrDefault(n => n.Id == VM.State.ActiveNetworkId)
            ?? VM.State.Networks.FirstOrDefault(n => n.CanConnect) ?? VM.State.Networks.FirstOrDefault();
        if (n == null) { Dialogs.Network(this, false); return; }
        if (!n.CanConnect) { Dialog.Message(this, n.Name, n.AccessLabel(VM.L)); return; }
        await Run("connect", new { networkId = n.Id });
    }
    public void OpenSettings(int page = 0) { if (settings != null) { settings.Activate(); return; } settings = Dialogs.Settings(this, page); settings.Closed += (_, _) => settings = null; settings.Show(); }
    void Admin() { if (Uri.TryCreate(VM.Settings.Server, UriKind.Absolute, out var uri) && uri.Scheme is "https" or "http") Open(AdminAddress(uri)); else OpenSettings(4); }
    public static string AdminAddress(Uri uri) { string path = uri.AbsolutePath.TrimEnd('/'); if (path.EndsWith("/api", StringComparison.Ordinal)) path = path[..^4]; return uri.GetLeftPart(UriPartial.Authority) + path + "/api/admin"; }
    public void Copy(string value) { if (value == "" || value == "—") return; try { Clipboard.SetText(value); } catch (Exception e) { Dialog.Message(this, VM.L["Ошибка"], e.Message); } }
    public void Open(string value) { try { Process.Start(new ProcessStartInfo(value) { UseShellExecute = true }); } catch (Exception e) { Dialog.Message(this, VM.L["Ошибка"], e.Message); } }
    public void Launch(string exe, params string[] values) { try { var start = new ProcessStartInfo(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.System), exe)) { UseShellExecute = true }; foreach (var value in values) start.ArgumentList.Add(value); Process.Start(start); } catch (Exception e) { Dialog.Message(this, VM.L["Ошибка"], e.Message); } }
    ContextMenu TrayMenu() { var menu = new ContextMenu(); Add(menu, "Открыть LinkLAN", Restore); Add(menu, "Настройки…", () => { Restore(); OpenSettings(); }); Add(menu, VM.State.Wanted ? "Отключиться" : "Подключиться", async () => await Power()); menu.Items.Add(new Separator()); Add(menu, "Выход", async () => await Quit()); return menu; }
    // The card also contains child rows and padding. Only its header is a target.
    static TreeViewItem? RowAt(object source)
    {
        var element = source as DependencyObject;
        while (element != null && element is not TreeViewItem)
        {
            if (element is FrameworkElement { Name: "PART_Header", TemplatedParent: TreeViewItem row }) return row;
            element = element is Visual ? VisualTreeHelper.GetParent(element) : LogicalTreeHelper.GetParent(element);
        }
        return null;
    }

    internal static NodeVM? NodeAt(object source) => RowAt(source)?.DataContext as NodeVM;

    NodeVM? lastPress;
    internal (bool Handled, NodeVM? Activate) PressTreeRow(object source, MouseButton button, int clicks)
    {
        var previous = lastPress;
        lastPress = null;
        if (button is not (MouseButton.Left or MouseButton.Right)) return default;
        var row = RowAt(source);
        if (row?.DataContext is not NodeVM node || !row.IsEnabled)
            return (button == MouseButton.Left && Ancestor<TreeViewItem>(source as DependencyObject) != null, null);

        row.Focus();
        row.SetCurrentValue(TreeViewItem.IsSelectedProperty, true);
        if (button == MouseButton.Right) return default; // Keep native context-menu handling.

        // ClickCount is based on time and position. A different row may now be under the cursor.
        if (clicks == 2 && previous == node) return (true, node.IsNetwork ? null : node);
        if (clicks == 1) lastPress = node;
        if (node.IsNetwork)
        {
            // The arrow has its own two-way binding and handles the release itself.
            if (Ancestor<System.Windows.Controls.Primitives.ToggleButton>(source as DependencyObject) != null)
                return default;
            node.Expanded = !node.Expanded;
        }
        return (true, null);
    }

    internal static string? ViewerPath(Func<string, bool> exists)
    {
        // Prefer a separately installed Viewer even if VPN bundles another copy.
        // LinkLAN runs elevated, so never search PATH or user-writable shortcuts.
        string[] roots = [Environment.GetFolderPath(Environment.SpecialFolder.ProgramFilesX86),
                          Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles)];
        foreach (var product in new[] { "Radmin Viewer 3", "Radmin VPN" })
        foreach (var root in roots)
        {
            if (!Path.IsPathFullyQualified(root)) continue;
            string file = Path.Combine(root, product, "Radmin.exe");
            if (exists(file)) return file;
        }
        return null;
    }

    internal readonly record struct ViewerMode(string Label, string? Switch = null)
    {
        internal string[] Arguments(string ip, int port)
        {
            if (port is < 1 or > 65535) throw new ArgumentOutOfRangeException(nameof(port));
            string target = "/connect:" + ip + (port == ViewerPort.Standard ? "" : ":" + port);
            return Switch == null ? [target] : [target, Switch];
        }
    }

    internal static readonly ViewerMode FullControl = new("Полное управление");
    internal static readonly ViewerMode[] ViewerModes =
        [FullControl, new("Только просмотр", "/noinput"), new("Передача файлов", "/file")];

    internal static bool ActivePeer(MainVM vm, NodeVM node, string ip, bool preview) =>
        !preview && vm.Connected && vm.State.ActiveNetworkId == node.NetworkId && node.Network.CanConnect &&
        node.Peer?.Status == "approved" && node.Ip == ip &&
        System.Net.IPAddress.TryParse(ip, out var address) &&
        address.AddressFamily == System.Net.Sockets.AddressFamily.InterNetwork && address.ToString() == ip &&
        vm.Networks.Any(n => n.Id == node.NetworkId && n.Children.Contains(node));

    void PeerDoubleClick(NodeVM node)
    {
        if (ActivePeer(VM, node, node.Ip, Preview) && ViewerPath(File.Exists) is string viewer)
            _ = StartViewer(node, node.Ip, viewer, FullControl);
        else Dialogs.Properties(this, node);
    }

    internal static string? UniqueViewerName(NodeVM node)
    {
        string name = node.Name.Trim();
        return name.Length > 0 && node.Network.Peers.Count(p =>
            string.Equals(p.Name.Trim(), name, StringComparison.OrdinalIgnoreCase)) == 1 ? name : null;
    }

    internal Task<ViewerPort> LookupViewerPort(NodeVM node, bool automatic = false)
    {
        if (Preview) return Task.FromResult(ViewerPort.Default);
        string book = VM.Settings.ViewerBook, ip = node.Ip;
        string? name = UniqueViewerName(node);
        int manual = automatic ? 0 : node.Peer?.ViewerPort ?? 0;
        return Task.Run(() => ViewerBook.Lookup(book, ip, name, manual));
    }

    async Task StartViewer(NodeVM node, string ip, string viewer, ViewerMode mode)
    {
        if (!ActivePeer(VM, node, ip, Preview)) return;
        var settings = VM.Settings;
        var name = UniqueViewerName(node);
        var manual = node.Peer?.ViewerPort;
        var port = await LookupViewerPort(node);
        // A refresh can remove or reassign a peer while the book is being read.
        if (Exiting || !ActivePeer(VM, node, ip, Preview) || VM.Settings.Server != settings.Server ||
            VM.Settings.ViewerBook != settings.ViewerBook || node.Peer?.ViewerPort != manual ||
            name != UniqueViewerName(node) || !File.Exists(viewer)) return;
        if (port.Source == PortSource.Conflict)
        {
            Dialogs.Properties(this, node);
            return;
        }
        Launch(viewer, mode.Arguments(ip, port.Port));
    }

    internal ContextMenu Context(NodeVM node, Func<string, bool>? viewerExists = null)
    {
        var menu = new ContextMenu();
        string id = node.NetworkId;
        bool owner = node.Network.OwnerId == VM.State.UserId;
        var l = VM.L;
        if (node.IsNetwork)
        {
            if (VM.State.ActiveNetworkId == id && VM.State.Wanted)
                Add(menu, "Отключиться", async () => await Run("disconnect"));
            else
                Add(menu, "Подключиться", async () => await Run("connect", new { networkId = id }), node.Network.CanConnect);
            Add(menu, node.Expanded ? "Свернуть сеть" : "Развернуть сеть", () => node.Expanded = !node.Expanded);
            Add(menu, "Копировать имя", () => Copy(node.Name));
            Add(menu, "Свойства", () => Dialog.Message(this, l["Свойства"] + ": " + node.Name,
                l["Имя сети"] + ": " + node.Name + "\nID: " + id + "\n" + l["Подсеть"] + ": " + node.Network.Subnet +
                "\n" + l["IP-адрес"] + ": " + node.Network.Ip + "\n" + l["Доступ"] + ": " + l[node.Network.Mode switch { "password" => "По паролю", "invite" => "По приглашению", "approval" => "По заявке", _ => "Только для участников" }] + (node.Network.GameListed ? "\n" + l["Опубликована в игровых сетях"] : "") +
                (node.AccessLabel == "" ? "" : "\n" + l["Статус"] + ": " + node.AccessLabel)));
            Add(menu, "Обновить", async () => await Run("refresh"));
            if (owner && node.Network.CanConnect)
            {
                menu.Items.Add(new Separator());
                Add(menu, "Переименовать сеть…", () => ClientOptions.NetworkEditor(this, node.Network, false).ShowDialog());
                if (node.Network.Mode == "password")
                    Add(menu, "Изменить пароль сети…", () => ClientOptions.NetworkEditor(this, node.Network, true).ShowDialog());
                if (node.Network.Mode == "approval")
                {
                    bool publish = !node.Network.GameListed;
                    string action = publish ? "Опубликовать в игровых сетях…" : "Скрыть из игровых сетей…";
                    string question = publish ? "Показать сеть «{0}» всем пользователям этого сервера? Вступление по заявке." :
                        "Убрать сеть «{0}» из каталога? Участники сохранят доступ.";
                    Add(menu, action, async () =>
                    {
                        if (Dialog.Confirm(this, l[action], string.Format(l[question], node.Name)))
                            await Run("listing", new { networkId = id, listed = publish });
                    });
                }
            }
            if (owner && !node.Network.GameListed) Add(menu, "Создать приглашение…", async () =>
            {
                var result = await Run("invite", new { networkId = id });
                if (result is JsonElement token && token.ValueKind == JsonValueKind.String)
                    Dialog.Message(this, l["Код приглашения"], token.GetString() ?? "", true);
            }, node.Network.CanConnect);
            menu.Items.Add(new Separator());
            string label = owner ? "Удалить сеть…" : "Покинуть сеть…";
            Add(menu, label, async () =>
            {
                string question = owner ? "Удалить сеть «{0}» для всех участников? Это действие нельзя отменить." : "Покинуть сеть «{0}»?";
                if (Dialog.Confirm(this, l[label], string.Format(l[question], node.Name)))
                    await Run(owner ? "delete" : "leave", new { networkId = id });
            }, owner ? !node.Network.Blocked : node.Network.Status != "blocked");
            return menu;
        }

        bool hasIp = System.Net.IPAddress.TryParse(node.Ip, out var address) &&
            address.AddressFamily == System.Net.Sockets.AddressFamily.InterNetwork;
        string ip = address?.ToString() ?? "";
        bool Active() => ActivePeer(VM, node, ip, Preview);
        Add(menu, "Копировать IP-адрес", () => Copy(node.Ip), hasIp);
        Add(menu, "Копировать имя", () => Copy(node.Name));
        menu.Items.Add(new Separator());
        Add(menu, "Пинг", () => { if (Active()) Launch("ping.exe", "-t", "-S", node.Network.Ip, ip); }, Active());
        Add(menu, "Общие папки", () => { if (Active()) Open("\\\\" + ip); }, Active());
        menu.Items.Add(new Separator());
        if (ViewerPath(viewerExists ?? File.Exists) is string viewer)
        {
            foreach (var mode in ViewerModes)
            {
                var item = Add(menu, mode.Label, async () => await StartViewer(node, ip, viewer, mode), Active());
                if (mode == FullControl) item.FontWeight = FontWeights.Bold;
            }
        }
        Add(menu, "Удалённый рабочий стол", () => { if (Active()) Launch("mstsc.exe", "/v:" + ip); }, Active());
        menu.Items.Add(new Separator());
        Add(menu, "Свойства", () => Dialogs.Properties(this, node));
        if (owner && node.Peer?.Id != VM.State.DeviceId)
        {
            menu.Items.Add(new Separator());
            var target = new { networkId = id, peerId = node.Id };
            if (node.Peer?.Status == "pending")
                Add(menu, "Одобрить устройство", async () => await Run("approve-member", target));
            void MemberAction(string label, string question, string method)
            {
                Add(menu, label, async () =>
                {
                    string message = string.Format(l[question], node.Name, node.Network.Name) +
                        "\n\n" + l["ID устройства"] + ": " + node.Id;
                    if (Dialog.Confirm(this, l[label], message)) await Run(method, target);
                });
            }
            MemberAction("Заблокировать устройство", "Заблокировать устройство «{0}» в сети «{1}»?", "block-member");
            MemberAction("Удалить устройство", "Удалить устройство «{0}» из сети «{1}»?", "remove-member");
        }
        return menu;
    }
    MenuItem Add(ContextMenu menu, string label, Action action, bool enabled = true) { var item = new MenuItem { Header = VM.L[label], IsEnabled = enabled }; item.Click += (_, _) => action(); menu.Items.Add(item); return item; }
    void QueueSave() { if (!ready || Exiting || Preview) return; save.Stop(); save.Start(); }
    public async Task SaveWindow() { if (!ready || Preview || saving) return; saving = true; try { var r = Window.WindowState == WindowState.Normal ? new Rect(Window.Left, Window.Top, Window.Width, Window.Height) : Window.RestoreBounds; if (!double.IsNaN(r.X) && r.Width >= LayoutPolicy.MinimumWidth && r.Height >= LayoutPolicy.MinimumHeight) await Engine.Call("settings", new { window = new WindowPosition { X = (int)r.X, Y = (int)r.Y, Width = (int)r.Width, Height = (int)r.Height, Positioned = true }, expanded = VM.Expanded }); } catch (Exception e) { Program.Log(e); } finally { saving = false; } }
    static T? Ancestor<T>(DependencyObject? element) where T : DependencyObject { while (element != null) { if (element is T value) return value; element = element is Visual ? VisualTreeHelper.GetParent(element) : LogicalTreeHelper.GetParent(element); } return null; }
}

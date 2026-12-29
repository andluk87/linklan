using System.Text.Json;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Data;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Shell;

namespace LinkLAN.Desktop;

public sealed class Dialog
{
    public Window Window { get; }
    public StackPanel Body { get; } = new();
    public DockPanel Content { get; } = new() { Margin = new Thickness(9) };
    public DockPanel Footer { get; } = new() { LastChildFill = false, Margin = new Thickness(9, 0, 9, 9), Visibility = Visibility.Collapsed };
    public TextBlock Error { get; } = new() { Style = Style("DialogError") };
    readonly StackPanel buttons = new() { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right };

    internal static T Identify<T>(T element, string id) where T : FrameworkElement
    {
        element.Name = id;
        AutomationProperties.SetAutomationId(element, id);
        return element;
    }

    internal static Style Style(string key) => (Style)Application.Current.FindResource(key);

    public Dialog(MainShell shell, string title, double width = 333, double height = 0)
    {
        Window = new Window
        {
            Title = title, Owner = shell.Window, Width = width, Height = height == 0 ? 400 : height,
            SizeToContent = height == 0 ? SizeToContent.Height : SizeToContent.Manual,
            MaxHeight = Math.Max(350, SystemParameters.WorkArea.Height - 40),
            ResizeMode = height == 0 ? ResizeMode.NoResize : ResizeMode.CanResize,
            WindowStartupLocation = WindowStartupLocation.CenterOwner, ShowInTaskbar = false,
            DataContext = shell.VM, Icon = shell.Window.Icon, FontSize = 12
        };
        TextOptions.SetTextFormattingMode(Window, TextFormattingMode.Display);
        WindowChrome.SetWindowChrome(Window, new WindowChrome
        {
            CaptionHeight = 32, ResizeBorderThickness = new Thickness(height == 0 ? 0 : 4),
            CornerRadius = new CornerRadius(8), GlassFrameThickness = new Thickness(0)
        });

        var header = new Grid();
        header.SetResourceReference(Panel.BackgroundProperty, "Caption");
        var label = new TextBlock
        {
            Margin = new Thickness(9, 0, 36, 0), FontSize = 14, FontWeight = FontWeights.Normal,
            TextTrimming = TextTrimming.CharacterEllipsis, VerticalAlignment = VerticalAlignment.Center
        };
        label.SetBinding(TextBlock.TextProperty, new Binding("Title") { Source = Window });
        header.Children.Add(label);
        var close = Identify(new Button
        {
            Content = "×", HorizontalAlignment = HorizontalAlignment.Right, Style = Style("TitleButton")
        }, "DialogClose");
        AutomationProperties.SetName(close, shell.VM.L["Закрыть"]);
        WindowChrome.SetIsHitTestVisibleInChrome(close, true);
        close.Click += (_, _) => Window.Close();
        header.Children.Add(close);

        var grid = new Grid();
        grid.RowDefinitions.Add(new() { Height = new GridLength(31) });
        grid.RowDefinitions.Add(new() { Height = new GridLength(1, GridUnitType.Star) });
        grid.RowDefinitions.Add(new() { Height = GridLength.Auto });
        grid.Children.Add(header);
        var shadow = new Border { Height = 3, VerticalAlignment = VerticalAlignment.Top, Opacity = 0.6, IsHitTestVisible = false };
        shadow.SetResourceReference(Border.BackgroundProperty, "TitleShadow");
        Grid.SetRow(shadow, 1);
        grid.Children.Add(shadow);

        Content.Children.Add(new ScrollViewer
        {
            Content = Body, VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled, Focusable = false
        });
        Grid.SetRow(Content, 1);
        grid.Children.Add(Content);
        DockPanel.SetDock(buttons, Dock.Right);
        Footer.Children.Add(buttons);
        Grid.SetRow(Footer, 2);
        grid.Children.Add(Footer);
        var frame = new Border { CornerRadius = new CornerRadius(8), BorderThickness = new Thickness(1), Child = grid };
        frame.SetResourceReference(Border.BackgroundProperty, "Background");
        frame.SetResourceReference(Border.BorderBrushProperty, "Frame");
        Window.Content = frame;

        Window.PreviewKeyDown += (_, e) =>
        {
            if (e.Key == Key.Escape) { Window.Close(); e.Handled = true; }
        };
    }

    public Button Button(string label, Action? action = null)
    {
        var button = new Button { Content = label, Style = Style("DialogButton") };
        if (buttons.Children.Count > 0) button.Margin = new Thickness(5, 0, 0, 0);
        if (action != null) button.Click += (_, _) => action();
        buttons.Children.Add(button);
        Footer.Visibility = Visibility.Visible;
        return button;
    }

    public static void Message(MainShell shell, string title, string text, bool copy = false)
    {
        var d = new Dialog(shell, title);
        d.Body.Children.Add(new TextBox
        {
            Text = text, IsReadOnly = true, TextWrapping = TextWrapping.Wrap,
            BorderThickness = new Thickness(0), Background = Brushes.Transparent
        });
        if (copy) d.Button(shell.VM.L["Копировать"], () => shell.Copy(text));
        d.Button(shell.VM.L["Закрыть"], d.Window.Close).IsDefault = true;
        d.Window.ShowDialog();
    }

    public static bool Confirm(MainShell shell, string title, string text)
    {
        var d = new Dialog(shell, title);
        d.Body.Children.Add(new TextBlock { Text = text, TextWrapping = TextWrapping.Wrap });
        bool yes = false;
        d.Button(shell.VM.L["Да"], () => { yes = true; d.Window.Close(); });
        d.Button(shell.VM.L["Отмена"], d.Window.Close);
        d.Window.ShowDialog();
        return yes;
    }
}

public static class Dialogs
{
    public static Window AboutWindow(MainShell shell)
    {
        var vm = shell.VM;
        var d = new Dialog(shell, vm.L["О программе LinkLAN"], 364);
        var layout = new DockPanel();
        var emblem = new Image { Source = shell.Window.Icon, Width = 72, Height = 72, Margin = new Thickness(0, 0, 10, 0) };
        RenderOptions.SetBitmapScalingMode(emblem, BitmapScalingMode.HighQuality);
        layout.Children.Add(emblem);

        var details = new StackPanel();
        details.Children.Add(new TextBlock { Text = $"LinkLAN v{vm.State.Version} · Windows x64", FontWeight = FontWeights.SemiBold });
        var project = new StackPanel();
        project.Children.Add(new TextBlock { Text = "C# / WPF · Go / Wintun" });
        var link = new TextBlock { Text = MainShell.ProjectUrl, TextDecorations = TextDecorations.Underline };
        link.SetResourceReference(TextBlock.ForegroundProperty, "Name");
        var open = new Button
        {
            Content = link, Style = Dialog.Style("IpButton"), HorizontalAlignment = HorizontalAlignment.Left,
            Margin = new Thickness(0, 5, 0, 0)
        };
        open.Click += (_, _) => shell.Open(MainShell.ProjectUrl);
        project.Children.Add(open);
        var panel = new Border
        {
            Padding = new Thickness(10), Margin = new Thickness(0, 6, 0, 4), BorderThickness = new Thickness(1),
            CornerRadius = new CornerRadius(10), Child = project
        };
        panel.SetResourceReference(Border.BackgroundProperty, "Sidebar");
        panel.SetResourceReference(Border.BorderBrushProperty, "GroupBorder");
        details.Children.Add(panel);
        layout.Children.Add(details);
        d.Body.Children.Add(layout);
        return d.Window;
    }

    public static Window Settings(MainShell shell, int initial = 0)
    {
        var vm = shell.VM;
        var d = new Dialog(shell, vm.L["Настройки"], 435, 381);
        d.Window.MinWidth = 405;
        d.Window.MinHeight = 330;
        var navigation = Dialog.Identify(new ListBox
        {
            BorderThickness = new Thickness(0), Background = Brushes.Transparent,
            ItemContainerStyle = Dialog.Style("Nav"), Padding = new Thickness(0),
            HorizontalContentAlignment = HorizontalAlignment.Stretch
        }, "SettingsNav");
        ScrollViewer.SetHorizontalScrollBarVisibility(navigation, ScrollBarVisibility.Disabled);
        var sidebar = new Border
        {
            Width = 144, CornerRadius = new CornerRadius(4), Child = navigation,
            Margin = new Thickness(0, 0, 9, 0), Padding = new Thickness(0, 4, 0, 4)
        };
        sidebar.SetResourceReference(Border.BackgroundProperty, "Sidebar");
        DockPanel.SetDock(sidebar, Dock.Left);
        d.Content.Children.Insert(0, sidebar);
        var page = Dialog.Identify(new StackPanel(), "SettingsPage");
        d.Body.Children.Add(page);
        d.Body.Children.Add(d.Error);

        (string Label, string Path)[] sections =
        [
            ("Тема", "M9,1 A8,8 0 1 0 9,17 C12,17 11,15 10,14 C9,12 10,11 12,11 L14,11 C20,11 17,1 9,1 Z M4,8 L4.5,8 M7,5 L7.5,5 M11,5 L11.5,5 M14,8 L14.5,8"),
            ("Язык", "M1,3 L12,3 M6,1 L6,3 M3,5 Q4,8 9,11 M10,3 Q9,8 2,13 M9,17 L13,7 L17,17 M11,14 L15,14"),
            ("Дополнительно", "M1,1 H17 V7 H1 Z M1,11 H17 V17 H1 Z M4,4 H5 M4,14 H5"),
            ("Уведомления", "M2,14 H16 M4,14 V8 A5,5 0 0 1 14,8 V14 M9,1 V3 M8,17 H10"),
            ("Сервер", "M2,1 H16 V17 H2 Z M4,5 H5 M8,5 H14 M4,9 H5 M8,9 H14 M4,13 H5 M8,13 H14"),
            ("Админ-панель", "M9,1 L16,4 V9 Q16,14 9,17 Q2,14 2,9 V4 Z M5,9 L8,12 L13,6")
        ];

        async Task<bool> Patch(object patch)
        {
            try { await shell.Patch(patch); d.Error.Text = ""; return true; }
            catch (Exception e) { d.Error.Text = vm.L[e.Message]; return false; }
        }
        void Label(string label)
        {
            page.Children.Add(new TextBlock
            {
                Text = vm.L[label], MinHeight = 24, Padding = new Thickness(0, 4, 0, 4), TextWrapping = TextWrapping.Wrap
            });
        }
        void Toggle(string label, bool value, Func<bool, object> patch)
        {
            Label(label);
            var toggle = new CheckBox { IsChecked = value, MinHeight = 32, Style = Dialog.Style("Switch") };
            AutomationProperties.SetName(toggle, vm.L[label]);
            void UpdateLabel() => toggle.Content = vm.L[toggle.IsChecked == true ? "Вкл." : "Выкл."];
            UpdateLabel();
            toggle.Click += async (_, _) =>
            {
                toggle.IsEnabled = false;
                UpdateLabel();
                try
                {
                    if (await Patch(patch(toggle.IsChecked == true))) value = toggle.IsChecked == true;
                    else { toggle.IsChecked = value; UpdateLabel(); }
                }
                finally { toggle.IsEnabled = true; }
            };
            page.Children.Add(toggle);
        }
        void Radio(Panel parent, string label, bool chosen, object patch)
        {
            var radio = new RadioButton { Content = vm.L[label], IsChecked = chosen };
            radio.Click += async (_, _) =>
            {
                if (!await Patch(patch)) { string error = d.Error.Text; Render(); d.Error.Text = error; }
            };
            parent.Children.Add(radio);
        }
        TextBox Field(string label, string value)
        {
            Label(label);
            var field = new TextBox { Text = value, Margin = new Thickness(0, 0, 0, 6) };
            AutomationProperties.SetName(field, vm.L[label]);
            page.Children.Add(field);
            return field;
        }
        Button ActionButton(string label)
        {
            var button = new Button
            {
                Content = vm.L[label], Margin = new Thickness(0, 6, 0, 0),
                HorizontalAlignment = HorizontalAlignment.Right, Style = Dialog.Style("DialogButton")
            };
            page.Children.Add(button);
            return button;
        }
        void Render()
        {
            page.Children.Clear();
            d.Error.Text = "";
            var p = vm.Settings;
            switch (navigation.SelectedIndex)
            {
                case 0:
                    Label("Выберите цветовую схему");
                    Radio(page, "Светлая", p.Theme == "light", new { theme = "light" });
                    Radio(page, "Тёмная", p.Theme == "dark", new { theme = "dark" });
                    Radio(page, "Автоматически", p.Theme == "auto", new { theme = "auto" });
                    break;
                case 1:
                    Label("Выберите язык");
                    var languages = new StackPanel();
                    var list = new Border { Child = languages, CornerRadius = new CornerRadius(4), Padding = new Thickness(9, 3, 5, 3) };
                    list.SetResourceReference(Border.BackgroundProperty, "Sidebar");
                    page.Children.Add(list);
                    Radio(languages, "Русский", p.Language == "ru", new { language = "ru" });
                    Radio(languages, "English", p.Language == "en", new { language = "en" });
                    break;
                case 2:
                    Toggle("Подключаться автоматически", p.AutoConnect, v => new { autoConnect = v });
                    Toggle("Запускать с Windows", p.StartAtLogon, v => new { startAtLogon = v });
                    Toggle("Запускать свёрнутым в трей", p.StartInTray, v => new { startInTray = v });
                    break;
                case 3:
                    Toggle("Уведомления на рабочем столе", p.NotifyDesktop, v => new { notifyDesktop = v });
                    Toggle("Разрешить звук", p.NotifySound, v => new { notifySound = v });
                    Toggle("Учитывать режим «Не беспокоить»", p.RespectFocus, v => new { respectFocus = v });
                    break;
                case 4:
                    var server = Field("Адрес API-сервера", p.Server);
                    var name = Field("Имя компьютера", p.DeviceName);
                    var button = ActionButton("Сохранить");
                    button.Click += async (_, _) =>
                    {
                        button.IsEnabled = false;
                        d.Error.Text = vm.L["Подключение…"];
                        try
                        {
                            await shell.Engine.Call("server", new { server = server.Text.Trim(), deviceName = name.Text.Trim() });
                            await shell.Refresh();
                            d.Error.Text = "";
                        }
                        catch (Exception e) { d.Error.Text = vm.L[e.Message]; }
                        finally { button.IsEnabled = true; }
                    };
                    break;
                case 5:
                    Label("Админ-панель");
                    page.Children.Add(new TextBlock
                    {
                        Text = vm.L["Панель откроется в браузере. Введите токен администратора на странице входа."],
                        TextWrapping = TextWrapping.Wrap, Margin = new Thickness(0, 0, 0, 6)
                    });
                    ActionButton("Открыть").Click += (_, _) =>
                    {
                        if (Uri.TryCreate(p.Server, UriKind.Absolute, out var uri) && uri.Scheme is "https" or "http")
                            shell.Open(MainShell.AdminAddress(uri));
                        else d.Error.Text = vm.L["Укажите сервер в настройках"];
                    };
                    break;
            }
        }
        void Culture()
        {
            int selected = navigation.SelectedIndex;
            navigation.Items.Clear();
            foreach (var section in sections)
            {
                var row = new DockPanel();
                var icon = new System.Windows.Shapes.Path
                {
                    Data = Geometry.Parse(section.Path), StrokeThickness = 1.4, StrokeLineJoin = PenLineJoin.Round,
                    StrokeStartLineCap = PenLineCap.Round, StrokeEndLineCap = PenLineCap.Round,
                    Width = 18, Height = 18, Stretch = Stretch.Uniform, Margin = new Thickness(0, 0, 8, 0)
                };
                icon.SetBinding(System.Windows.Shapes.Shape.StrokeProperty, new Binding("Foreground")
                {
                    RelativeSource = new RelativeSource(RelativeSourceMode.FindAncestor, typeof(ListBoxItem), 1)
                });
                row.Children.Add(icon);
                row.Children.Add(new TextBlock { Text = vm.L[section.Label], FontSize = 12, TextWrapping = TextWrapping.Wrap });
                AutomationProperties.SetName(row, vm.L[section.Label]);
                navigation.Items.Add(row);
            }
            navigation.SelectedIndex = selected >= 0 ? selected : Math.Clamp(initial, 0, sections.Length - 1);
            d.Window.Title = vm.L["Настройки"];
        }
        navigation.SelectionChanged += (_, _) => Render();
        Culture();
        vm.CultureChanged += Culture;
        d.Window.Closed += (_, _) => vm.CultureChanged -= Culture;
        return d.Window;
    }

    public static void Network(MainShell shell, bool create) => NetworkWindow(shell, create).ShowDialog();

    public static Window NetworkWindow(MainShell shell, bool create)
    {
        var vm = shell.VM;
        var l = vm.L;
        var d = new Dialog(shell, l[create ? "Создать сеть" : "Присоединиться к сети"], create ? 333 : 360);
        var name = Dialog.Identify(new TextBox(), "NetworkName");
        var pass = Dialog.Identify(new PasswordBox(), "NetworkPassword");
        var confirmation = create ? Dialog.Identify(new PasswordBox(), "NetworkConfirmation") : null;
        var invite = !create ? Dialog.Identify(new TextBox(), "NetworkInviteCode") : null;

        var form = new StackPanel();
        void AddField(Panel parent, string label, Control field, double labelWidth)
        {
            var row = new DockPanel();
            if (parent.Children.Count > 0) row.Margin = new Thickness(0, 6, 0, 0);
            row.Children.Add(new TextBlock
            {
                Text = l[label] + ":", Width = labelWidth, Padding = new Thickness(0, 0, 5, 0),
                TextWrapping = TextWrapping.Wrap, LineHeight = 14
            });
            AutomationProperties.SetName(field, l[label]);
            field.VerticalAlignment = VerticalAlignment.Top;
            row.Children.Add(field);
            parent.Children.Add(row);
        }
        double width = l.Language == "en" ? 91 : create ? 81 : 63;
        AddField(form, "Имя сети", name, width);
        AddField(form, "Пароль", pass, width);
        System.Windows.Controls.Primitives.ToggleButton mode;
        if (create)
        {
            AddField(form, "Подтвердите пароль", confirmation!, width);
            d.Body.Children.Add(form);
            mode = new CheckBox
            {
                Content = new TextBlock { Text = l["По приглашению"], TextWrapping = TextWrapping.Wrap },
                Style = Dialog.Style("Switch"), VerticalAlignment = VerticalAlignment.Center
            };
            d.Footer.LastChildFill = true;
            d.Footer.Children.Add(mode);
        }
        else
        {
            d.Content.Margin = new Thickness(10, 6, 10, 10);
            d.Footer.Margin = new Thickness(10, 0, 10, 6);
            var tabs = new StackPanel { Orientation = Orientation.Horizontal };
            var passwordTab = new RadioButton { Content = l["По паролю"], IsChecked = true, Style = Dialog.Style("FormTab") };
            mode = new RadioButton { Content = l["По приглашению"], Style = Dialog.Style("FormTab") };
            tabs.Children.Add(passwordTab);
            tabs.Children.Add(mode);
            d.Body.Children.Add(tabs);
            var codeForm = new StackPanel { Visibility = Visibility.Collapsed, VerticalAlignment = VerticalAlignment.Center };
            AddField(codeForm, "Код приглашения", invite!, 108);
            var fields = new Grid { MinHeight = 54 };
            fields.Children.Add(form);
            fields.Children.Add(codeForm);
            var card = new Border { Child = fields, Padding = new Thickness(9, 9, 9, 14), CornerRadius = new CornerRadius(0, 10, 10, 10) };
            card.SetResourceReference(Border.BackgroundProperty, "Panel");
            d.Body.Children.Add(card);
            mode.Checked += (_, _) => { form.Visibility = Visibility.Collapsed; codeForm.Visibility = Visibility.Visible; };
            mode.Unchecked += (_, _) => { form.Visibility = Visibility.Visible; codeForm.Visibility = Visibility.Collapsed; };
        }
        Dialog.Identify(mode, "NetworkInviteMode");
        AutomationProperties.SetName(mode, l["По приглашению"]);
        d.Body.Children.Add(d.Error);
        bool sending = false;
        var submit = Dialog.Identify(d.Button(l[create ? "Создать" : "Присоединиться"]), "NetworkSubmit");
        submit.IsDefault = true;
        submit.Click += async (_, _) => await Submit();
        Dialog.Identify(d.Button(l["Отмена"], d.Window.Close), "NetworkCancel");
        static bool Filled(PasswordBox field)
        {
            using var value = field.SecurePassword;
            return value.Length > 0;
        }
        void UpdateSubmit()
        {
            bool byCode = mode.IsChecked == true;
            submit.IsEnabled = !sending && (byCode && !create
                ? !string.IsNullOrWhiteSpace(invite!.Text)
                : !string.IsNullOrWhiteSpace(name.Text) && (!create || byCode ||
                    (Filled(pass) && Filled(confirmation!))));
        }
        void UpdateMode()
        {
            pass.IsEnabled = mode.IsChecked != true;
            if (confirmation != null) confirmation.IsEnabled = pass.IsEnabled;
            if (invite != null)
            {
                invite.IsEnabled = mode.IsChecked == true;
                name.IsEnabled = !invite.IsEnabled;
            }
            d.Error.Text = "";
            UpdateSubmit();
        }
        mode.Checked += (_, _) => UpdateMode();
        mode.Unchecked += (_, _) => UpdateMode();
        name.TextChanged += (_, _) => UpdateSubmit();
        if (invite != null) invite.TextChanged += (_, _) => UpdateSubmit();
        if (create)
        {
            pass.PasswordChanged += (_, _) => UpdateSubmit();
            confirmation!.PasswordChanged += (_, _) => UpdateSubmit();
        }
        UpdateMode();
        d.Window.Loaded += (_, _) => name.Focus();
        return d.Window;

        async Task Submit()
        {
            bool byCode = mode.IsChecked == true;
            if (byCode && invite != null && string.IsNullOrWhiteSpace(invite.Text))
            {
                d.Error.Text = l["Введите код приглашения"];
                invite.Focus();
                return;
            }
            // Never read a password from a disabled input or send an unused credential.
            object request = byCode
                ? create ? new { name = name.Text.Trim(), mode = "invite" }
                         : new { mode = "invite", invite = invite!.Text.Trim() }
                : new { name = name.Text.Trim(), mode = "password", password = pass.Password, confirm = confirmation?.Password };
            sending = true;
            UpdateSubmit();
            try
            {
                var result = await shell.Engine.Call(create ? "create" : "join", request);
                pass.Clear();
                confirmation?.Clear();
                await shell.Refresh();
                if (!d.Window.IsVisible) return;
                d.Window.Close();
                if (!create && result.ValueKind == JsonValueKind.String &&
                    vm.Networks.FirstOrDefault(n => n.Id == result.GetString()) is { Network.Status: "pending" } pending)
                    Dialog.Message(shell, pending.Name, l["Заявка отправлена владельцу сети"]);
            }
            catch (Exception e) { d.Error.Text = l[e.Message]; }
            finally { sending = false; UpdateSubmit(); }
        }
    }

    public static void Properties(MainShell shell, NodeVM node) => PropertiesWindow(shell, node).ShowDialog();

    public static Window PropertiesWindow(MainShell shell, NodeVM node)
    {
        var l = shell.VM.L;
        var d = new Dialog(shell, l["Свойства"] + ": " + node.Name, 322);
        StackPanel Section(string title)
        {
            var rows = new StackPanel();
            var group = new GroupBox { Header = l[title], Content = rows };
            if (d.Body.Children.Count > 0) group.Margin = new Thickness(0, 9, 0, 0);
            d.Body.Children.Add(group);
            return rows;
        }
        void Row(Panel rows, string label, string value, double width)
        {
            var row = new DockPanel { MinHeight = 20 };
            var key = new TextBlock
            {
                Text = l[label] + ":", Width = width, Padding = new Thickness(0, 0, 3, 0), TextWrapping = TextWrapping.Wrap
            };
            row.Children.Add(key);
            var text = new TextBox
            {
                Text = string.IsNullOrEmpty(value) ? "—" : value, IsReadOnly = true, IsReadOnlyCaretVisible = false,
                MinHeight = 0, Padding = new Thickness(0), BorderThickness = new Thickness(0),
                Background = Brushes.Transparent, ToolTip = value == "" ? null : value
            };
            AutomationProperties.SetName(text, l[label]);
            row.Children.Add(text);
            rows.Children.Add(row);
        }
        var device = Section("Свойства");
        double shortLabel = l.Language == "en" ? 44 : 34;
        Row(device, "Имя", node.Name, shortLabel);
        Row(device, "ID", node.Id, shortLabel);
        Row(device, "IPv4", node.Ip, shortLabel);
        Row(device, "Отпечаток ключа", node.Peer?.Fingerprint ?? "", 107);

        var network = Section("Состояние сети");
        double networkLabel = l.Language == "en" ? 92 : 76;
        Row(network, "Имя сети", node.Network.Name, networkLabel);
        Row(network, "Роль", l[node.Network.OwnerId == node.Peer?.UserId ? "Администратор" : "Участник"], networkLabel);

        var connection = Section("Статус подключения");
        Row(connection, "Статус", node.Peer?.Status == "pending" ? l["Ожидает принятия"] : l[node.Online ? "В сети" : "Не в сети"], 99);
        Row(connection, "Тип соединения", node.Peer?.Route ?? "", 99);
        Row(connection, "Задержка", node.Peer is { Measured: true, Reachable: true, RttMs: long ms }
            ? (ms < 1 ? "<1" : ms.ToString()) + " ms" : "—", 99);
        return d.Window;
    }
}

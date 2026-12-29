using System.Text.Json;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using Microsoft.Win32;

namespace LinkLAN.Desktop;

internal static class ViewerOptions
{
    internal static Window BookWindow(MainShell shell, Window owner)
    {
        var l = shell.VM.L;
        var d = new Dialog(shell, l["Адресная книга Radmin"], 390);
        d.Window.Owner = owner;
        string original = shell.VM.Settings.ViewerBook;
        string selected = original;
        d.Body.Children.Add(new TextBlock
        {
            Text = l["LinkLAN читает порт из книги Radmin Viewer. Подключение идёт по IP из LinkLAN."],
            TextWrapping = TextWrapping.Wrap, Margin = new Thickness(0, 0, 0, 7)
        });
        var path = Dialog.Identify(new TextBox
        {
            IsReadOnly = true, TextWrapping = TextWrapping.Wrap, MaxHeight = 95,
            VerticalScrollBarVisibility = ScrollBarVisibility.Auto
        }, "ViewerBookPath");
        AutomationProperties.SetName(path, d.Window.Title);
        d.Body.Children.Add(path);
        var actions = new StackPanel
        {
            Orientation = Orientation.Horizontal, Margin = new Thickness(0, 8, 0, 4)
        };
        d.Body.Children.Add(actions);
        var choose = new Button { Style = Dialog.Style("DialogButton"), Content = l["Выбрать файл…"], IsEnabled = !shell.Preview };
        var reset = new Button
        {
            Style = Dialog.Style("DialogButton"), Content = l["По умолчанию"], Margin = new Thickness(6, 0, 0, 0)
        };
        actions.Children.Add(choose);
        actions.Children.Add(reset);
        d.Body.Children.Add(d.Error);
        var save = d.Button(l["Сохранить"]);
        d.Button(l["Отмена"], d.Window.Close);
        void ShowPath()
        {
            path.Text = selected != "" ? selected :
                shell.Preview ? @"%APPDATA%\Radmin\radmin.rpb" : ViewerBook.DefaultPath;
            reset.IsEnabled = selected.Length > 0;
            save.IsEnabled = selected != original && !shell.Preview;
            d.Error.Text = "";
        }
        reset.Click += (_, _) => { selected = ""; ShowPath(); };
        choose.Click += (_, _) =>
        {
            var pick = new OpenFileDialog
            {
                Title = d.Window.Title, Filter = "Radmin Viewer (*.rpb)|*.rpb",
                CheckFileExists = true, AddToRecent = false
            };
            if (pick.ShowDialog(d.Window) != true) return;
            selected = pick.FileName;
            ShowPath();
        };
        save.IsDefault = true;
        save.Click += async (_, _) =>
        {
            d.Body.IsEnabled = save.IsEnabled = false;
            try
            {
                if (selected.Length != 0)
                {
                    if (selected.StartsWith('\\') || !System.IO.Path.IsPathFullyQualified(selected))
                        throw new InvalidOperationException("Укажите локальный путь к файлу адресной книги .rpb");
                    var check = await Task.Run(() => ViewerBook.Lookup(selected, "", null));
                    if (check.Source == PortSource.Unavailable)
                        throw new InvalidOperationException("Не удалось прочитать книгу. Выберите файл RPB версии 4.");
                }
                if (!d.Window.IsVisible) return;
                await shell.Patch(new { viewerBook = selected });
                if (d.Window.IsVisible) d.Window.Close();
            }
            catch (Exception ex) { d.Error.Text = l[ex.Message]; }
            finally { d.Body.IsEnabled = save.IsEnabled = true; }
        };
        ShowPath();
        return d.Window;
    }

    internal static void AddPort(MainShell shell, Dialog d, Panel section, NodeVM node)
    {
        var l = shell.VM.L;
        string server = shell.VM.Settings.Server;
        int original = node.Peer?.ViewerPort ?? 0;
        var row = new StackPanel { Orientation = Orientation.Horizontal };
        var field = Dialog.Identify(new TextBox
        {
            Width = 70, Text = original == 0 ? "" : original.ToString(), VerticalContentAlignment = VerticalAlignment.Center
        }, "ViewerPort");
        AutomationProperties.SetName(field, l["Порт Radmin"]);
        var auto = new Button
        {
            Content = l["Автоматически"], Style = Dialog.Style("DialogButton"), Margin = new Thickness(8, 0, 0, 0)
        };
        row.Children.Add(new TextBlock { Text = l["Порт"], VerticalAlignment = VerticalAlignment.Center, Width = 49 });
        row.Children.Add(field);
        row.Children.Add(auto);
        section.Children.Add(row);
        var hint = Dialog.Identify(new TextBlock
        {
            TextWrapping = TextWrapping.Wrap, Margin = new Thickness(0, 5, 0, 0)
        }, "ViewerPortHint");
        section.Children.Add(hint);
        d.Body.Children.Add(d.Error);
        var save = Dialog.Identify(d.Button(l["Сохранить"]), "SaveViewerPort");
        save.IsDefault = true;
        d.Button(l["Закрыть"], d.Window.Close);
        ViewerPort? found = null;
        void Update()
        {
            bool valid = ViewerPort.TryManual(field.Text, out int port);
            bool manual = field.Text.Trim().Length != 0;
            auto.IsEnabled = manual;
            d.Error.Text = valid ? "" : l["Укажите порт от 1 до 65535"];
            save.IsEnabled = valid && original != port && !shell.Preview;
            hint.Text = !valid ? "" : manual ? l["Порт для этого компьютера задан вручную."] : found switch
            {
                { Source: PortSource.Address } p => string.Format(l["Порт {0} из книги по IP"], p.Port),
                { Source: PortSource.Name } p => string.Format(l["Порт {0} из книги по имени"], p.Port),
                { Source: PortSource.Conflict } => l["В книге разные порты для этого IP. Укажите порт вручную."],
                { Source: PortSource.Unavailable } => l["Книга недоступна. Стандартный порт 4899."],
                null => l["Чтение адресной книги…"],
                _ => l["Автоматически · стандартный порт 4899"]
            };
        }
        auto.Click += (_, _) => field.Clear();
        field.TextChanged += (_, _) => Update();
        d.Window.Loaded += async (_, _) => { found = await shell.LookupViewerPort(node, automatic: true); Update(); };
        save.Click += async (_, _) =>
        {
            if (shell.Preview || !ViewerPort.TryManual(field.Text, out int port)) return;
            d.Body.IsEnabled = save.IsEnabled = false;
            try
            {
                if (server != shell.VM.Settings.Server || !shell.VM.Networks.Any(n => n.Children.Contains(node)))
                    throw new InvalidOperationException("Участник сети недоступен");
                var state = await shell.Engine.Call("viewer-port", new { networkId = node.NetworkId, peerId = node.Id, port });
                shell.VM.Apply(state.Deserialize<PublicState>(EngineClient.Json) ?? throw new InvalidOperationException("Участник сети недоступен"));
                if (d.Window.IsVisible) d.Window.Close();
            }
            catch (Exception ex) { d.Error.Text = l[ex.Message]; }
            finally { d.Body.IsEnabled = save.IsEnabled = true; }
        };
        Update();
    }
}

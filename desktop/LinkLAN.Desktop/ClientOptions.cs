using System.Text;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Automation;

namespace LinkLAN.Desktop;

internal static class ClientOptions
{
    static void Label(Panel parent, string text)
    {
        parent.Children.Add(new TextBlock
        {
            Text = text, Margin = new Thickness(0, 4, 0, 4), TextWrapping = TextWrapping.Wrap
        });
    }

    static T Field<T>(Panel parent, string name, string label, T element) where T : Control
    {
        Label(parent, label);
        AutomationProperties.SetName(element, label);
        parent.Children.Add(Dialog.Identify(element, name));
        return element;
    }

    static Button Save(MainShell shell, Dialog d, string id, Func<Task> submit)
    {
        var save = Dialog.Identify(d.Button(shell.VM.L["Сохранить"]), id);
        d.Button(shell.VM.L["Отмена"], d.Window.Close);
        d.Body.Children.Add(d.Error);
        save.IsDefault = true;
        save.Click += async (_, _) =>
        {
            save.IsEnabled = false;
            d.Body.IsEnabled = false;
            d.Error.Text = "";
            try
            {
                await submit();
                await shell.Refresh();
                if (d.Window.IsVisible) d.Window.Close();
            }
            catch (Exception ex) { d.Error.Text = shell.VM.L[ex.Message]; }
            finally { save.IsEnabled = true; d.Body.IsEnabled = true; }
        };
        return save;
    }

    public static Window ProxyWindow(MainShell shell, Window owner)
    {
        var vm = shell.VM;
        var l = vm.L;
        var p = vm.Settings;
        var d = new Dialog(shell, l["Прокси-сервер"], 354);
        d.Window.Owner = owner;
        var enabled = Dialog.Identify(new CheckBox
        {
            IsChecked = p.ProxyHost.Length > 0, Style = Dialog.Style("Switch"),
            Content = l["Использовать HTTP-прокси"], MinHeight = 28
        }, "ProxyEnabled");
        d.Body.Children.Add(enabled);
        var form = new StackPanel();
        d.Body.Children.Add(form);
        var address = new DockPanel();
        form.Children.Add(address);
        var side = new StackPanel { Width = 70, Margin = new Thickness(8, 0, 0, 0) };
        DockPanel.SetDock(side, Dock.Right);
        address.Children.Add(side);
        var left = new StackPanel();
        address.Children.Add(left);
        var host = Field(left, "ProxyHost", l["Адрес без схемы"], new TextBox { Text = p.ProxyHost, MaxLength = 253 });
        var port = Field(side, "ProxyPort", l["Порт"], new TextBox { Text = p.ProxyPort == 0 ? "8080" : p.ProxyPort.ToString(), MaxLength = 5 });
        var user = Field(form, "ProxyUser", l["Имя пользователя"], new TextBox { Text = p.ProxyUser, MaxLength = 128 });
        var password = Field(form, "ProxyPassword", l["Пароль"], new PasswordBox { MaxLength = 512 });
        CheckBox? clear = null;
        if (p.ProxyPasswordSaved)
        {
            Label(form, l["Оставьте поле пустым, чтобы сохранить пароль этого прокси."]);
            clear = new CheckBox { Content = l["Удалить сохранённый пароль"], Style = Dialog.Style("Switch"), MinHeight = 26 };
            clear.Click += (_, _) => password.IsEnabled = clear.IsChecked != true;
            form.Children.Add(clear);
        }
        Label(d.Body, l["Только для доверенного прокси. Он видит логин и пароль. Прямой UDP идёт отдельно. При сохранении VPN переподключится."]);
        void Update() => form.IsEnabled = enabled.IsChecked == true;
        enabled.Checked += (_, _) => Update();
        enabled.Unchecked += (_, _) => Update();
        Update();
        Save(shell, d, "SaveProxy", async () =>
        {
            bool use = enabled.IsChecked == true;
            if (!int.TryParse(port.Text, out int number) && use) throw new InvalidOperationException("Укажите адрес прокси без схемы и порт от 1 до 65535");
            string? secret = !use || clear?.IsChecked == true ? "" : password.Password.Length == 0 ? null : password.Password;
            await shell.Engine.Call("proxy", new { enabled = use, host = host.Text.Trim(), port = number, user = user.Text.Trim(), password = secret });
        });
        d.Window.Closed += (_, _) => password.Clear();
        return d.Window;
    }

    public static Window NetworkEditor(MainShell shell, NetworkInfo network, bool password)
    {
        var l = shell.VM.L;
        var d = new Dialog(shell, l[password ? "Изменить пароль сети" : "Переименовать сеть"]);
        if (password)
        {
            Label(d.Body, network.Name);
            var first = Field(d.Body, "NewPassword", l["Новый пароль"], new PasswordBox { MaxLength = 256 });
            var second = Field(d.Body, "ConfirmNewPassword", l["Подтвердите пароль"], new PasswordBox { MaxLength = 256 });
            Label(d.Body, l["Уже подключённые участники сохранят доступ."]);
            Save(shell, d, "SaveNetworkPassword", async () =>
            {
                if (first.Password != second.Password || Encoding.UTF8.GetByteCount(first.Password) is < 12 or > 256)
                    throw new InvalidOperationException("Введите пароль от 12 символов и одинаковое подтверждение");
                await shell.Engine.Call("network-password", new { networkId = network.Id, password = first.Password, confirm = second.Password });
            });
            d.Window.Loaded += (_, _) => first.Focus();
            d.Window.Closed += (_, _) => { first.Clear(); second.Clear(); };
        }
        else
        {
            var name = Field(d.Body, "NetworkNewName", l["Имя сети"], new TextBox { Text = network.Name, MaxLength = 100 });
            if (network.GameListed) Label(d.Body, l["Новое имя появится в списке игровых сетей."]);
            Save(shell, d, "SaveNetworkName", async () =>
            {
                if (Encoding.UTF8.GetByteCount(name.Text.Trim()) is < 1 or > 100)
                    throw new InvalidOperationException("Имя сети должно занимать от 1 до 100 байт");
                await shell.Engine.Call("rename-network", new { networkId = network.Id, name = name.Text.Trim() });
            });
            d.Window.Loaded += (_, _) => { name.Focus(); name.SelectAll(); };
        }
        return d.Window;
    }
}

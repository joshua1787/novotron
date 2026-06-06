import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../app_providers.dart';
import 'pos_domain.dart';

class StaffPosScreen extends ConsumerStatefulWidget {
  const StaffPosScreen({super.key});

  @override
  ConsumerState<StaffPosScreen> createState() => _StaffPosScreenState();
}

class _StaffPosScreenState extends ConsumerState<StaffPosScreen> {
  final _pairCodeController = TextEditingController();
  final _staffIdController = TextEditingController(text: 'staff-1');
  final _pinController = TextEditingController();
  final _discountController = TextEditingController();
  final _discountReasonController = TextEditingController();
  final _cancelReasonController = TextEditingController();
  final _managerStaffController = TextEditingController(text: 'manager-1');
  final _managerPinController = TextEditingController();
  final _reversalReasonController = TextEditingController();
  final _splitCashController = TextEditingController();
  final _splitUpiController = TextEditingController();
  final _splitCardController = TextEditingController();

  final Map<String, PosCartLine> _cart = {};
  String? _deviceId;
  String? _deviceToken;
  String? _staffId;
  String? _staffSessionToken;
  String? _currentBillId;
  String? _lastPaidBillId;
  String? _selectedCategory;
  StaffRole _staffRole = StaffRole.cashier;
  int _appliedDiscountPaise = 0;
  bool _loading = false;
  String? _message;
  String? _error;

  @override
  void initState() {
    super.initState();
    _selectedCategory = demoCatalog.first.category;
    WidgetsBinding.instance.addPostFrameCallback((_) => _restoreSession());
  }

  @override
  void dispose() {
    _pairCodeController.dispose();
    _staffIdController.dispose();
    _pinController.dispose();
    _discountController.dispose();
    _discountReasonController.dispose();
    _cancelReasonController.dispose();
    _managerStaffController.dispose();
    _managerPinController.dispose();
    _reversalReasonController.dispose();
    _splitCashController.dispose();
    _splitUpiController.dispose();
    _splitCardController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final categories = demoCatalog
        .map((item) => item.category)
        .toSet()
        .toList();
    final selectedItems = demoCatalog
        .where((item) => item.category == _selectedCategory)
        .toList(growable: false);
    final totals = calculateTotals(
      _cart.values,
      discountPaise: _appliedDiscountPaise,
    );

    return Scaffold(
      appBar: AppBar(
        title: const Text('Staff POS'),
        actions: [
          IconButton(
            tooltip: 'New bill',
            onPressed: _loading ? null : _newBill,
            icon: const Icon(Icons.add_box_outlined),
          ),
        ],
      ),
      body: SafeArea(
        child: ListView(
          padding: const EdgeInsets.all(16),
          children: [
            _SessionPanel(
              deviceId: _deviceId,
              staffId: _staffId,
              staffRole: _staffRole,
              onRoleChanged: (role) => setState(() => _staffRole = role),
              pairCodeController: _pairCodeController,
              staffIdController: _staffIdController,
              pinController: _pinController,
              onPair: _loading ? null : _pairDevice,
              onClockIn: _deviceToken == null || _loading ? null : _clockIn,
            ),
            const SizedBox(height: 16),
            if (_message != null) _StatusBanner(message: _message!),
            if (_error != null) _ErrorBanner(message: _error!),
            const SizedBox(height: 8),
            if (_staffSessionToken != null)
              LayoutBuilder(
                builder: (context, constraints) {
                  final wide = constraints.maxWidth >= 900;
                  final catalog = _CatalogPanel(
                    categories: categories,
                    selectedCategory: _selectedCategory,
                    items: selectedItems,
                    onCategorySelected: (category) {
                      setState(() => _selectedCategory = category);
                    },
                    onItemPressed: _loading ? null : _addItem,
                  );
                  final cart = _CartPanel(
                    billId: _currentBillId,
                    lines: _cart.values.toList(growable: false),
                    totals: totals,
                    discountController: _discountController,
                    discountReasonController: _discountReasonController,
                    cancelReasonController: _cancelReasonController,
                    splitCashController: _splitCashController,
                    splitUpiController: _splitUpiController,
                    splitCardController: _splitCardController,
                    onQuantity: _loading ? null : _changeQuantity,
                    onApplyDiscount: _loading ? null : _applyDiscount,
                    onPayment: _loading ? null : _takeFullPayment,
                    onSplitPayment: _loading ? null : _takeSplitPayment,
                    onCancel: _loading ? null : _cancelBill,
                  );
                  if (!wide) {
                    return Column(
                      children: [catalog, const SizedBox(height: 16), cart],
                    );
                  }
                  return Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Expanded(flex: 3, child: catalog),
                      const SizedBox(width: 16),
                      Expanded(flex: 2, child: cart),
                    ],
                  );
                },
              ),
            if (_staffSessionToken != null) ...[
              const SizedBox(height: 16),
              _ReversalPanel(
                lastPaidBillId: _lastPaidBillId,
                managerStaffController: _managerStaffController,
                managerPinController: _managerPinController,
                reversalReasonController: _reversalReasonController,
                onReverse: _loading ? null : _reverseLastPaidBill,
              ),
            ],
          ],
        ),
      ),
    );
  }

  Future<void> _restoreSession() async {
    final tokens = ref.read(tokenStoreProvider);
    final deviceId = await tokens.readDeviceId();
    final deviceToken = await tokens.readDeviceToken();
    final staffId = await tokens.readStaffId();
    final staffToken = await tokens.readStaffSessionToken();
    if (!mounted) {
      return;
    }
    setState(() {
      _deviceId = deviceId;
      _deviceToken = deviceToken;
      _staffId = staffId;
      _staffSessionToken = staffToken;
    });
  }

  Future<void> _pairDevice() async {
    final code = _pairCodeController.text.trim();
    if (code.isEmpty) {
      _setError('Pair code is required.');
      return;
    }
    await _runAction(() async {
      final identity = await ref
          .read(deviceIdentityRepositoryProvider)
          .loadOrCreate();
      final pairing = await ref
          .read(devicePairingClientProvider)
          .pair(code: code, identity: identity);
      await ref
          .read(tokenStoreProvider)
          .saveDeviceSession(
            deviceId: pairing.deviceId,
            deviceToken: pairing.deviceToken,
          );
      await ref.read(deviceIdentityRepositoryProvider).markPaired(code: code);
      setState(() {
        _deviceId = pairing.deviceId;
        _deviceToken = pairing.deviceToken;
        _message = 'Device paired.';
      });
    });
  }

  Future<void> _clockIn() async {
    final deviceToken = _deviceToken;
    if (deviceToken == null) {
      _setError('Pair the device first.');
      return;
    }
    await _runAction(() async {
      final session = await ref
          .read(staffAuthClientProvider)
          .clockIn(
            deviceToken: deviceToken,
            staffId: _staffIdController.text.trim(),
            pin: _pinController.text,
          );
      await ref
          .read(tokenStoreProvider)
          .saveStaffSession(
            staffId: session.staffId,
            staffSessionToken: session.staffSessionToken,
          );
      setState(() {
        _staffId = session.staffId;
        _staffSessionToken = session.staffSessionToken;
        _message = 'Clock-in complete.';
      });
    });
  }

  Future<void> _addItem(PosCatalogItem item) async {
    await _ensureBill();
    final billId = _currentBillId;
    final deviceId = _deviceId;
    if (billId == null || deviceId == null) {
      return;
    }
    await _runAction(() async {
      await ref
          .read(localBillRepositoryProvider)
          .addLineOffline(billId: billId, deviceId: deviceId, item: item);
      _cart[item.id] = (_cart[item.id] ?? PosCartLine(item: item, quantity: 0))
          .copyWith(quantity: (_cart[item.id]?.quantity ?? 0) + 1);
      _message = 'Item added.';
    });
  }

  Future<void> _changeQuantity(PosCartLine line, int delta) async {
    final billId = _currentBillId;
    final deviceId = _deviceId;
    if (billId == null || deviceId == null) {
      return;
    }
    await _runAction(() async {
      await ref
          .read(localBillRepositoryProvider)
          .addLineOffline(
            billId: billId,
            deviceId: deviceId,
            item: line.item,
            quantityDelta: delta,
          );
      final next = line.quantity + delta;
      if (next <= 0) {
        _cart.remove(line.item.id);
      } else {
        _cart[line.item.id] = line.copyWith(quantity: next);
      }
    });
  }

  Future<void> _applyDiscount() async {
    final billId = _currentBillId;
    final deviceId = _deviceId;
    if (billId == null || deviceId == null) {
      _setError('Start a bill before discounting.');
      return;
    }
    final discount = _rupeesToPaise(_discountController.text);
    await _runAction(() async {
      await ref
          .read(localBillRepositoryProvider)
          .applyDiscountOffline(
            billId: billId,
            deviceId: deviceId,
            staffRole: _staffRole,
            discountPaise: discount,
            reason: _discountReasonController.text,
          );
      _appliedDiscountPaise = discount;
      _message = 'Discount applied.';
    });
  }

  Future<void> _takeFullPayment(PaymentMethod method) async {
    final totals = calculateTotals(
      _cart.values,
      discountPaise: _appliedDiscountPaise,
    );
    await _takePayment(method, totals.totalPaise);
  }

  Future<void> _takeSplitPayment() async {
    final parts = <PaymentMethod, int>{
      PaymentMethod.cash: _rupeesToPaise(_splitCashController.text),
      PaymentMethod.upi: _rupeesToPaise(_splitUpiController.text),
      PaymentMethod.card: _rupeesToPaise(_splitCardController.text),
    }..removeWhere((_, amount) => amount <= 0);
    final totals = calculateTotals(
      _cart.values,
      discountPaise: _appliedDiscountPaise,
    );
    final splitTotal = parts.values.fold<int>(0, (sum, amount) => sum + amount);
    if (splitTotal != totals.totalPaise) {
      _setError('Split total must match ${formatPaise(totals.totalPaise)}.');
      return;
    }
    for (final entry in parts.entries) {
      await _takePayment(entry.key, entry.value, keepBillOpen: true);
    }
    _finishPaidBill();
  }

  Future<void> _takePayment(
    PaymentMethod method,
    int amountPaise, {
    bool keepBillOpen = false,
  }) async {
    final billId = _currentBillId;
    final deviceId = _deviceId;
    if (billId == null || deviceId == null || _cart.isEmpty) {
      _setError('Cart is empty.');
      return;
    }
    await _runAction(() async {
      await ref
          .read(localBillRepositoryProvider)
          .takePaymentOffline(
            billId: billId,
            deviceId: deviceId,
            method: method,
            amountPaise: amountPaise,
          );
      _message = '${method.label} payment saved.';
      if (!keepBillOpen) {
        _finishPaidBill();
      }
    });
  }

  Future<void> _cancelBill() async {
    final billId = _currentBillId;
    final deviceId = _deviceId;
    if (billId == null || deviceId == null) {
      _setError('No open bill to cancel.');
      return;
    }
    await _runAction(() async {
      await ref
          .read(localBillRepositoryProvider)
          .cancelBillOffline(
            billId: billId,
            deviceId: deviceId,
            reason: _cancelReasonController.text,
          );
      _newBill();
      _message = 'Bill cancelled.';
    });
  }

  Future<void> _reverseLastPaidBill() async {
    final billId = _lastPaidBillId;
    final deviceId = _deviceId;
    if (billId == null || deviceId == null) {
      _setError('No paid bill selected.');
      return;
    }
    await _runAction(() async {
      await ref
          .read(localBillRepositoryProvider)
          .reversePaidBillOffline(
            billId: billId,
            deviceId: deviceId,
            managerStaffId: _managerStaffController.text.trim(),
            managerPinVerified: _managerPinController.text.length >= 4,
            reason: _reversalReasonController.text,
          );
      _lastPaidBillId = null;
      _message = 'Reversal event saved.';
    });
  }

  Future<void> _ensureBill() async {
    if (_currentBillId != null) {
      return;
    }
    final deviceId = _deviceId;
    if (deviceId == null) {
      _setError('Pair and clock in before billing.');
      return;
    }
    final billId = await ref
        .read(localBillRepositoryProvider)
        .openBillOffline(
          deviceId: deviceId,
          outletId: 'offline-outlet',
          staffId: _staffId,
        );
    setState(() {
      _currentBillId = billId;
      _message = 'New bill opened.';
    });
  }

  Future<void> _runAction(Future<void> Function() action) async {
    setState(() {
      _loading = true;
      _error = null;
      _message = null;
    });
    try {
      await action();
    } on Object catch (error) {
      _setError(error.toString().replaceFirst('Bad state: ', ''));
    } finally {
      if (mounted) {
        setState(() => _loading = false);
      }
    }
  }

  void _newBill() {
    setState(() {
      _currentBillId = null;
      _cart.clear();
      _appliedDiscountPaise = 0;
      _discountController.clear();
      _discountReasonController.clear();
      _cancelReasonController.clear();
      _splitCashController.clear();
      _splitUpiController.clear();
      _splitCardController.clear();
    });
  }

  void _finishPaidBill() {
    setState(() {
      _lastPaidBillId = _currentBillId;
      _currentBillId = null;
      _cart.clear();
      _appliedDiscountPaise = 0;
      _discountController.clear();
      _discountReasonController.clear();
      _cancelReasonController.clear();
      _splitCashController.clear();
      _splitUpiController.clear();
      _splitCardController.clear();
    });
  }

  void _setError(String message) {
    if (!mounted) {
      return;
    }
    setState(() {
      _error = message;
      _message = null;
    });
  }

  int _rupeesToPaise(String raw) {
    final normalized = raw.trim();
    if (normalized.isEmpty) {
      return 0;
    }
    final rupees = double.tryParse(normalized) ?? 0;
    return (rupees * 100).round();
  }
}

class _SessionPanel extends StatelessWidget {
  const _SessionPanel({
    required this.deviceId,
    required this.staffId,
    required this.staffRole,
    required this.onRoleChanged,
    required this.pairCodeController,
    required this.staffIdController,
    required this.pinController,
    required this.onPair,
    required this.onClockIn,
  });

  final String? deviceId;
  final String? staffId;
  final StaffRole staffRole;
  final ValueChanged<StaffRole> onRoleChanged;
  final TextEditingController pairCodeController;
  final TextEditingController staffIdController;
  final TextEditingController pinController;
  final VoidCallback? onPair;
  final VoidCallback? onClockIn;

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border.all(color: Theme.of(context).dividerColor),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Wrap(
          spacing: 12,
          runSpacing: 12,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            _StateChip(
              icon: Icons.devices,
              label: deviceId == null ? 'Unpaired' : 'Paired',
            ),
            SizedBox(
              width: 130,
              child: TextField(
                controller: pairCodeController,
                decoration: const InputDecoration(labelText: 'Pair code'),
                keyboardType: TextInputType.number,
                inputFormatters: [FilteringTextInputFormatter.digitsOnly],
              ),
            ),
            FilledButton.icon(
              onPressed: onPair,
              icon: const Icon(Icons.link),
              label: const Text('Pair'),
            ),
            _StateChip(
              icon: Icons.badge_outlined,
              label: staffId == null ? 'No staff' : staffId!,
            ),
            SizedBox(
              width: 170,
              child: TextField(
                controller: staffIdController,
                decoration: const InputDecoration(labelText: 'Staff ID'),
              ),
            ),
            SizedBox(
              width: 110,
              child: TextField(
                controller: pinController,
                obscureText: true,
                decoration: const InputDecoration(labelText: 'PIN'),
                keyboardType: TextInputType.number,
              ),
            ),
            DropdownMenu<StaffRole>(
              initialSelection: staffRole,
              label: const Text('Role'),
              onSelected: (role) {
                if (role != null) {
                  onRoleChanged(role);
                }
              },
              dropdownMenuEntries: StaffRole.values
                  .map(
                    (role) => DropdownMenuEntry(value: role, label: role.label),
                  )
                  .toList(growable: false),
            ),
            FilledButton.icon(
              onPressed: onClockIn,
              icon: const Icon(Icons.login),
              label: const Text('Clock in'),
            ),
          ],
        ),
      ),
    );
  }
}

class _CatalogPanel extends StatelessWidget {
  const _CatalogPanel({
    required this.categories,
    required this.selectedCategory,
    required this.items,
    required this.onCategorySelected,
    required this.onItemPressed,
  });

  final List<String> categories;
  final String? selectedCategory;
  final List<PosCatalogItem> items;
  final ValueChanged<String> onCategorySelected;
  final ValueChanged<PosCatalogItem>? onItemPressed;

  @override
  Widget build(BuildContext context) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: categories
              .map(
                (category) => ChoiceChip(
                  label: Text(category),
                  selected: category == selectedCategory,
                  onSelected: (_) => onCategorySelected(category),
                ),
              )
              .toList(growable: false),
        ),
        const SizedBox(height: 12),
        GridView.builder(
          shrinkWrap: true,
          physics: const NeverScrollableScrollPhysics(),
          itemCount: items.length,
          gridDelegate: const SliverGridDelegateWithMaxCrossAxisExtent(
            maxCrossAxisExtent: 180,
            mainAxisExtent: 112,
            mainAxisSpacing: 10,
            crossAxisSpacing: 10,
          ),
          itemBuilder: (context, index) {
            final item = items[index];
            return OutlinedButton(
              onPressed: onItemPressed == null
                  ? null
                  : () => onItemPressed!.call(item),
              style: OutlinedButton.styleFrom(
                alignment: Alignment.centerLeft,
                padding: const EdgeInsets.all(12),
                shape: RoundedRectangleBorder(
                  borderRadius: BorderRadius.circular(8),
                ),
              ),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                mainAxisAlignment: MainAxisAlignment.center,
                children: [
                  Text(
                    item.name,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                  const SizedBox(height: 8),
                  Text(formatPaise(item.pricePaise)),
                ],
              ),
            );
          },
        ),
      ],
    );
  }
}

class _CartPanel extends StatelessWidget {
  const _CartPanel({
    required this.billId,
    required this.lines,
    required this.totals,
    required this.discountController,
    required this.discountReasonController,
    required this.cancelReasonController,
    required this.splitCashController,
    required this.splitUpiController,
    required this.splitCardController,
    required this.onQuantity,
    required this.onApplyDiscount,
    required this.onPayment,
    required this.onSplitPayment,
    required this.onCancel,
  });

  final String? billId;
  final List<PosCartLine> lines;
  final PosTotals totals;
  final TextEditingController discountController;
  final TextEditingController discountReasonController;
  final TextEditingController cancelReasonController;
  final TextEditingController splitCashController;
  final TextEditingController splitUpiController;
  final TextEditingController splitCardController;
  final void Function(PosCartLine line, int delta)? onQuantity;
  final VoidCallback? onApplyDiscount;
  final ValueChanged<PaymentMethod>? onPayment;
  final VoidCallback? onSplitPayment;
  final VoidCallback? onCancel;

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border.all(color: Theme.of(context).dividerColor),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              billId == null ? 'Cart' : 'Bill ${billId!.substring(0, 8)}',
              style: Theme.of(context).textTheme.titleLarge,
            ),
            const Divider(),
            if (lines.isEmpty)
              const Padding(
                padding: EdgeInsets.symmetric(vertical: 24),
                child: Text('No items'),
              )
            else
              ...lines.map(
                (line) => ListTile(
                  contentPadding: EdgeInsets.zero,
                  title: Text(line.item.name),
                  subtitle: Text(formatPaise(line.item.pricePaise)),
                  trailing: SizedBox(
                    width: 138,
                    child: Row(
                      mainAxisAlignment: MainAxisAlignment.end,
                      children: [
                        IconButton(
                          tooltip: 'Decrease',
                          onPressed: onQuantity == null
                              ? null
                              : () => onQuantity!.call(line, -1),
                          icon: const Icon(Icons.remove_circle_outline),
                        ),
                        SizedBox(
                          width: 28,
                          child: Text(
                            '${line.quantity}',
                            textAlign: TextAlign.center,
                          ),
                        ),
                        IconButton(
                          tooltip: 'Increase',
                          onPressed: onQuantity == null
                              ? null
                              : () => onQuantity!.call(line, 1),
                          icon: const Icon(Icons.add_circle_outline),
                        ),
                      ],
                    ),
                  ),
                ),
              ),
            const SizedBox(height: 8),
            _TotalsView(totals: totals),
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                SizedBox(
                  width: 120,
                  child: TextField(
                    controller: discountController,
                    decoration: const InputDecoration(labelText: 'Discount Rs'),
                    keyboardType: TextInputType.number,
                  ),
                ),
                SizedBox(
                  width: 210,
                  child: TextField(
                    controller: discountReasonController,
                    decoration: const InputDecoration(labelText: 'Reason'),
                  ),
                ),
                FilledButton.tonalIcon(
                  onPressed: onApplyDiscount,
                  icon: const Icon(Icons.percent),
                  label: const Text('Apply'),
                ),
              ],
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: PaymentMethod.values
                  .map(
                    (method) => FilledButton.icon(
                      onPressed: onPayment == null
                          ? null
                          : () => onPayment!.call(method),
                      icon: const Icon(Icons.payments_outlined),
                      label: Text(method.label),
                    ),
                  )
                  .toList(growable: false),
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: [
                _SplitField(label: 'Cash Rs', controller: splitCashController),
                _SplitField(label: 'UPI Rs', controller: splitUpiController),
                _SplitField(label: 'Card Rs', controller: splitCardController),
                FilledButton.tonalIcon(
                  onPressed: onSplitPayment,
                  icon: const Icon(Icons.splitscreen_outlined),
                  label: const Text('Split'),
                ),
              ],
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: [
                SizedBox(
                  width: 240,
                  child: TextField(
                    controller: cancelReasonController,
                    decoration: const InputDecoration(
                      labelText: 'Cancel reason',
                    ),
                  ),
                ),
                OutlinedButton.icon(
                  onPressed: onCancel,
                  icon: const Icon(Icons.cancel_outlined),
                  label: const Text('Cancel'),
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

class _SplitField extends StatelessWidget {
  const _SplitField({required this.label, required this.controller});

  final String label;
  final TextEditingController controller;

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: 96,
      child: TextField(
        controller: controller,
        decoration: InputDecoration(labelText: label),
        keyboardType: TextInputType.number,
      ),
    );
  }
}

class _TotalsView extends StatelessWidget {
  const _TotalsView({required this.totals});

  final PosTotals totals;

  @override
  Widget build(BuildContext context) {
    final rows = [
      ('Subtotal', totals.subtotalPaise),
      ('Discount', -totals.discountPaise),
      ('GST', totals.gstPaise),
      ('Total', totals.totalPaise),
    ];
    return Column(
      children: rows
          .map(
            (row) => Padding(
              padding: const EdgeInsets.symmetric(vertical: 2),
              child: Row(
                children: [
                  Expanded(child: Text(row.$1)),
                  Text(
                    formatPaise(row.$2),
                    style: row.$1 == 'Total'
                        ? Theme.of(context).textTheme.titleMedium
                        : null,
                  ),
                ],
              ),
            ),
          )
          .toList(growable: false),
    );
  }
}

class _ReversalPanel extends StatelessWidget {
  const _ReversalPanel({
    required this.lastPaidBillId,
    required this.managerStaffController,
    required this.managerPinController,
    required this.reversalReasonController,
    required this.onReverse,
  });

  final String? lastPaidBillId;
  final TextEditingController managerStaffController;
  final TextEditingController managerPinController;
  final TextEditingController reversalReasonController;
  final VoidCallback? onReverse;

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border.all(color: Theme.of(context).dividerColor),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Wrap(
          spacing: 8,
          runSpacing: 8,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            _StateChip(
              icon: Icons.receipt_long_outlined,
              label: lastPaidBillId == null
                  ? 'No paid bill'
                  : 'Paid ${lastPaidBillId!.substring(0, 8)}',
            ),
            SizedBox(
              width: 160,
              child: TextField(
                controller: managerStaffController,
                decoration: const InputDecoration(labelText: 'Manager ID'),
              ),
            ),
            SizedBox(
              width: 110,
              child: TextField(
                controller: managerPinController,
                obscureText: true,
                decoration: const InputDecoration(labelText: 'PIN'),
              ),
            ),
            SizedBox(
              width: 220,
              child: TextField(
                controller: reversalReasonController,
                decoration: const InputDecoration(labelText: 'Reversal reason'),
              ),
            ),
            FilledButton.tonalIcon(
              onPressed: onReverse,
              icon: const Icon(Icons.undo),
              label: const Text('Reverse'),
            ),
          ],
        ),
      ),
    );
  }
}

class _StateChip extends StatelessWidget {
  const _StateChip({required this.icon, required this.label});

  final IconData icon;
  final String label;

  @override
  Widget build(BuildContext context) {
    return Chip(
      avatar: Icon(icon, size: 18),
      label: Text(label),
      visualDensity: VisualDensity.compact,
    );
  }
}

class _StatusBanner extends StatelessWidget {
  const _StatusBanner({required this.message});

  final String message;

  @override
  Widget build(BuildContext context) {
    return Material(
      color: Theme.of(context).colorScheme.secondaryContainer,
      borderRadius: BorderRadius.circular(8),
      child: Padding(padding: const EdgeInsets.all(12), child: Text(message)),
    );
  }
}

class _ErrorBanner extends StatelessWidget {
  const _ErrorBanner({required this.message});

  final String message;

  @override
  Widget build(BuildContext context) {
    return Material(
      color: Theme.of(context).colorScheme.errorContainer,
      borderRadius: BorderRadius.circular(8),
      child: Padding(padding: const EdgeInsets.all(12), child: Text(message)),
    );
  }
}

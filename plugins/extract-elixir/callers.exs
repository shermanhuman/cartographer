defmodule Cartographer.ElixirCallers do
  @moduledoc """
  The calls no function body shows: a framework's callbacks, module-level
  code, quotes, router forms, `{Mod, :fun, args}` and the places that may
  call a function by a name known only at runtime. With them, a function
  without a caller is one nobody calls. See docs/facts-format.md.
  """

  # Callbacks of libraries whose modules often leave out @impl. A behaviour
  # of Elixir or OTP is asked for its own.
  @callbacks %{
    "Plug" => ~w(init/1 call/2),
    "Phoenix.LiveView" =>
      ~w(mount/3 handle_params/3 render/1 handle_event/3 handle_info/2 handle_call/3 handle_cast/2 handle_async/3 terminate/2),
    "Phoenix.LiveComponent" => ~w(mount/1 update/2 update_many/1 render/1 handle_event/3 handle_async/3),
    "Phoenix.Channel" => ~w(join/3 handle_in/3 handle_out/3 handle_info/2 handle_call/3 handle_cast/2 terminate/2),
    "Oban.Worker" => ~w(perform/1 new/2 backoff/1 timeout/1),
    "Ecto.Migration" => ~w(up/0 down/0 change/0)
  }
  # What a framework calls on a module it is handed: a supervisor's child, a
  # plug, an on_mount hook, a view (`render_errors` in config).
  @handed ~w(child_spec start_link on_mount init call render)
  @public ~w(def defmacro defdelegate)

  @doc """
  `{calls, top_functions, script_modules, notes}`, from the parsed sources
  and the document's `:modules` and `:functions`. `:outside` are the
  module-level and quoted calls that name a function here, `:called` what the
  function bodies call, `:entrypoints` the settings' patterns, `:root` the
  repository and `:test?` whether a path is test code.
  """
  def calls(parsed, %{functions: functions, test?: test?} = given) do
    # Each function by what a call names: its module, name and arities.
    by_name = Enum.group_by(functions, &{module(&1), &1.name})
    find = fn module, name, min ->
      for f <- Map.get(by_name, {module, name}, []), f.arity >= min, do: f
    end

    exact = fn module, name, arity ->
      Enum.find(Map.get(by_name, {module, name}, []), &(arity in &1.min_arity..&1.arity))
    end

    values = MapSet.new(parsed.values)

    entries = for e <- given.entrypoints, do: {e, Enum.filter(functions, &entry?(e, &1))}

    known =
      for(
        c <- given.outside,
        f = exact.(c.module, c.name, c.arity),
        do: call(c.from, f, c.kind, if(c.quoted, do: "heuristic", else: "precise"), c.file, c.line)
      ) ++
        callbacks(parsed, functions, values) ++
        for(r <- parsed.routed, n <- r.names, f <- find.(r.module, n, 0), do: call(r.from, f, "route", "precise", r.file, r.line)) ++
        for(m <- parsed.mfas, f <- find.(m.module, m.name, m.min), do: call(m.from, f, "mfa", "heuristic", m.file, m.name)) ++
        for({_, fs} <- entries, f <- fs, do: call(top(f), f, "entry", "precise", f.file, f.line))

    live =
      for({to, file} <- given.called, not test?.(file), id = id(to, exact), into: MapSet.new(), do: id)
      |> MapSet.union(for c <- known, c.from != c.to, not test?.(c.file), into: MapSet.new(), do: c.to)

    # A LiveView's hooks and plugs get the module the router names.
    handed = for r <- parsed.routed, into: values, do: r.module

    uncalled =
      for f <- functions,
          f.kind in @public and MapSet.member?(handed, module(f)),
          not MapSet.member?(live, f.id) and not test?.(f.file),
          do: f

    calls = located(known ++ possible(parsed, uncalled, test?), functions, given.root)
    {tops, scripts} = tops(calls, Map.new(given.modules, &{&1.id, &1}))

    notes =
      for {e, []} <- entries,
          do: %{kind: "entrypoint_not_found", message: "entrypoints: #{e} matches no function"}

    {calls, tops, scripts, notes}
  end

  defp module(f), do: f.module |> String.split(":", parts: 2) |> List.last()
  defp id({module, name, arity}, exact), do: with(%{id: id} <- exact.(module, name, arity), do: id)
  defp id(id, _exact), do: id

  # With `to`: the core keeps a call's own precision only when its id is given.
  defp call(from, f, kind, precision, file, line) do
    target = %{module: module(f), name: f.name, arity: f.arity}
    %{from: from, to: f.id, target: target, kind: kind, precision: precision, file: file, line: line}
  end

  # `Mod.fun`, `Mod.fun/2` or `Mod.prefix*`: something outside the code calls it.
  defp entry?(pattern, f) do
    name = "#{module(f)}.#{f.name}"

    case String.split(pattern, "*") do
      [prefix, ""] -> f.kind in @public and String.starts_with?(name, prefix) and String.starts_with?(prefix, module(f) <> ".")
      _ -> pattern == name or Enum.any?(f.min_arity..f.arity, &(pattern == "#{name}/#{&1}"))
    end
  end

  # --- callbacks --------------------------------------------------------------

  defp callbacks(parsed, functions, values) do
    impls = MapSet.new(parsed.impls)
    own = Enum.group_by(parsed.callbacks, &elem(&1, 0), fn {_, name, arity} -> "#{name}/#{arity}" end)

    behaviours =
      Enum.group_by(
        parsed.behaviours ++ Enum.map(parsed.uses, &{&1.module, used(&1)}),
        &elem(&1, 0),
        &elem(&1, 1)
      )

    # Worked out once per behaviour: most are used by many modules.
    expected =
      for b <- behaviours |> Map.values() |> Enum.concat() |> Enum.uniq(), into: %{} do
        {b, Map.get(own, b) || Map.get(@callbacks, b) || runtime(b)}
      end

    for f <- functions,
        f.kind in @public,
        m = module(f),
        MapSet.member?(impls, f.id) or String.starts_with?(f.name, "__") or
          (f.name in @handed and MapSet.member?(values, m)) or
          Enum.any?(Map.get(behaviours, m, []), &expected?(expected[&1], f)),
        do: call(top(f), f, "callback", "precise", f.file, f.line)
  end

  defp expected?(callbacks, f), do: Enum.any?(f.min_arity..f.arity, &("#{f.name}/#{&1}" in callbacks))

  # `use ShopWeb, :live_view` of a helper this repository doesn't define.
  defp used(%{kind: "live_view"}), do: "Phoenix.LiveView"
  defp used(%{kind: "live_component"}), do: "Phoenix.LiveComponent"
  defp used(%{use: module}), do: module

  defp runtime(":" <> erlang), do: runtime_callbacks(erlang)
  defp runtime(name), do: runtime_callbacks("Elixir." <> name)

  defp runtime_callbacks(name) do
    # One atom per behaviour a project names: Mix.Task has none until loaded.
    module = String.to_atom(name)

    if Code.ensure_loaded?(module) and function_exported?(module, :behaviour_info, 1),
      do: for({n, a} <- module.behaviour_info(:callbacks), do: "#{n}/#{a}"),
      else: []
  end

  # --- possible calls ----------------------------------------------------------

  # A function nothing calls whose module is handed around, and whose name
  # is written as an atom or called on a value (`mod.words()`): that place
  # may call it. Code that isn't a test comes first.
  defp possible(parsed, uncalled, test?) do
    wanted = MapSet.new(uncalled, & &1.name)

    named =
      for(n <- parsed.names, MapSet.member?(wanted, n.name), do: {n.from, n.file, n.name})
      |> Enum.uniq()
      |> Enum.sort_by(fn {_, file, _} -> test?.(file) end)
      |> Enum.group_by(&elem(&1, 2))

    dynamic =
      for c <- parsed.calls ++ parsed.outside, c.kind == "dynamic", MapSet.member?(wanted, c.name), into: %{} do
        {{c.name, c.arity}, {c.from, c.file, c.line}}
      end

    for f <- uncalled,
        # A function that writes its own name doesn't call itself by that.
        others = Enum.reject(Map.get(named, f.name, []), &(elem(&1, 0) == f.id)),
        {from, file, line} <- [Enum.find_value(f.min_arity..f.arity, &dynamic[{f.name, &1}]) || List.first(others)],
        do: call(from, f, "possible", "candidate", file, line)
  end

  # --- lines and module-level functions -----------------------------------------

  # An atom has no line in the syntax tree: a call that has its name instead
  # gets the first line that writes it, from where its function starts.
  defp located(calls, functions, root) do
    starts = Map.new(functions, &{&1.id, &1.line})
    files = for c <- calls, is_binary(c.line), uniq: true, do: c.file

    lines =
      Map.new(files, fn file ->
        {file, root |> Path.join(file) |> File.read!() |> String.split("\n") |> Enum.with_index(1)}
      end)

    calls
    |> Enum.map(fn
      %{line: name} = c when is_binary(name) ->
        start = Map.get(starts, c.from, 1)
        written = ~r/:"?#{Regex.escape(name)}\b|\b#{Regex.escape(name)}"?:/
        %{c | line: Enum.find_value(lines[c.file], start, fn {text, l} -> l >= start and text =~ written && l end)}

      c ->
        c
    end)
    |> Enum.uniq()
    |> Enum.sort_by(&{&1.file, &1.line, &1.from, &1.to, &1.kind})
  end

  defp top(f), do: "#{f.module}.(top)/0"

  # `Mod.(top)/0` for each module whose own code calls something, and
  # `path.(top)/0` with a module of its own for code in none. Its fingerprint
  # follows what it calls.
  defp tops(calls, modules) do
    calls
    |> Enum.filter(&String.ends_with?(&1.from, ".(top)/0"))
    |> Enum.group_by(& &1.from, & &1.to)
    |> Enum.sort()
    |> Enum.map(fn {id, to} ->
      mid = String.replace_suffix(id, ".(top)/0", "")
      module = Map.get_lazy(modules, mid, fn -> script(mid) end)
      hash = :crypto.hash(:sha256, to |> Enum.uniq() |> Enum.sort() |> Enum.join("\n"))

      top = %{
        id: id,
        module: mid,
        name: "(top)",
        arity: 0,
        min_arity: 0,
        kind: "top",
        file: module.file,
        line: module.line,
        clauses: [module.line],
        fingerprint: Base.encode16(hash, case: :lower)
      }

      {top, if(not is_map_key(modules, mid), do: module)}
    end)
    |> Enum.unzip()
    |> then(fn {tops, scripts} -> {tops, Enum.reject(scripts, &is_nil/1)} end)
  end

  defp script(id) do
    [_, file] = String.split(id, ":", parts: 2)
    %{id: id, name: file, namespace: Path.split(file), file: file, line: 1, language: "elixir"}
  end
end
